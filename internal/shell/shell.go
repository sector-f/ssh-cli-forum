// Package shell is the command line a member uses once connected: the prompt,
// the commands, tab completion, and the virtual filesystem of boards, threads,
// rooms and members that cd, ls and show move around in.
//
// Run serves one connection. Every command calls into a service.Session, which
// decides what the member may do. The shell only hides the commands that the
// member cannot use.
package shell

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

type shell struct {
	session *service.Session
	user    service.User
	// lastSeen is when the member was last here before this connection, or the
	// zero time if they have never been here.
	lastSeen time.Time

	// out receives command output, and events receives what other members do in
	// the room. In production, both writers are the member's terminal, which
	// redraws the prompt under anything written while the member is typing. They
	// are separate writers so that a test can read a command's output without a
	// room event landing in the middle of it.
	out    io.Writer
	events io.Writer
	// readLine shows the prompt and returns what the member types. It returns
	// ErrInterrupted when the member presses Ctrl-C, ErrPasted with a line that
	// came from a paste, and another error when they press Ctrl-D on an empty
	// line or the connection ends.
	readLine func(prompt string) (string, error)
	// readText is like readLine, but it reads a title or a subject, so it offers
	// no tab completion and no command history.
	readText func(prompt string) (string, error)
	// editText opens the editor for a post, a message or a bio. See
	// Terminal.Edit.
	editText func(ctx context.Context, verb string, limit int) (string, bool)

	location *pathNode
	fs       virtualFilesystem

	roomID   int
	presence *service.Presence
	// watching is closed when the goroutine reading presence's events has
	// finished.
	watching chan struct{}
	// evicted holds the presence that the room dropped. The goroutine that reads
	// events sets it, and the main loop acts on it, so only one goroutine changes
	// location.
	evicted atomic.Pointer[service.Presence]
	// done is set by a command that ends the session. serve returns once the
	// command that set it has finished.
	done bool
}

// Run serves one connection until the member exits or disconnects. It records
// each command in t's history, and gives t the shell's tab completion.
func Run(
	ctx context.Context,
	t *Terminal,
	session *service.Session,
	user service.User,
	lastSeen time.Time,
	notices <-chan string,
) {
	sh := newShell(session, user, lastSeen)
	sh.useTerminal(ctx, t)

	go sh.printNotices(notices)
	t.SetBracketedPaste(true)
	defer t.SetBracketedPaste(false)
	sh.serve(ctx, t.history.record)
}

// useTerminal makes t the shell's input and output, and gives t the shell's
// tab completion.
func (sh *shell) useTerminal(ctx context.Context, t *Terminal) {
	sh.out, sh.events = t, t
	sh.readLine, sh.readText, sh.editText = t.ReadLine, t.ReadText, t.Edit
	t.complete = completer{sh: sh, ctx: ctx}.complete
}

// newShell builds the model for one signed-in member. Tests build it the
// same way, so they run the real services.
func newShell(session *service.Session, user service.User, lastSeen time.Time) *shell {
	root := &pathNode{object: rootDirectory{currentUsername: user.Username}}
	return &shell{
		session: session, user: user, lastSeen: lastSeen,
		out: io.Discard, events: io.Discard,
		editText: func(context.Context, string, int) (string, bool) { return "", false },
		location: root,
		fs:       virtualFilesystem{session: session, username: user.Username, root: root, timezone: user.Location()},
	}
}

// serve reads and runs commands until the member leaves. It saves each command
// to history, but never the text of a post being written.
func (sh *shell) serve(ctx context.Context, saveHistory func(string)) {
	defer sh.leaveRoom()
	sh.welcome(ctx)

	for {
		sh.moveOutOfEvictedRoom()
		line, err := sh.readLine(sh.prompt())
		if errors.Is(err, ErrInterrupted) {
			continue // Ctrl-C discards the line
		}
		if errors.Is(err, ErrPasted) {
			sh.addOutput("Pasted line not run: " + line)
			continue
		}
		if err != nil { // Ctrl-D on an empty line, or the connection ended
			return
		}
		// An eviction can arrive while the member is waiting at the prompt.
		sh.moveOutOfEvictedRoom()
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		saveHistory(line)
		sh.execute(ctx, line)
		if sh.done {
			return
		}
	}
}

// moveOutOfEvictedRoom moves the member out of a room that dropped them. The
// goroutine that noticed the eviction has already told the member why.
func (sh *shell) moveOutOfEvictedRoom() {
	evicted := sh.evicted.Swap(nil)
	if evicted == nil || evicted != sh.presence {
		return
	}
	if _, ok := sh.currentRoom(); ok && sh.location.Parent() != nil {
		sh.location = sh.location.Parent()
	}
	sh.roomID = 0
	sh.presence = nil
}

func cleanTerminalText(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, value)
}

func (sh *shell) prompt() string {
	return sh.user.Username + "@community:" + sh.location.Path() + "> "
}

// addOutput prints text, one line at a time.
func (sh *shell) addOutput(value string) {
	writeLines(sh.out, value)
}

// writeLines prints each line of value to w.
func writeLines(w io.Writer, value string) {
	for _, line := range strings.Split(strings.TrimRight(value, "\n"), "\n") {
		// Forum content is untrusted terminal output. Strip control characters
		// so posts cannot inject ANSI escape sequences into SSH clients.
		// A tab is a control character too, so expand it before stripping them.
		line = strings.ReplaceAll(line, "\t", tabSpaces)
		fmt.Fprintln(w, cleanTerminalText(line))
	}
}

func (sh *shell) fail(err error) {
	if err != nil {
		sh.addOutput("Error: " + err.Error())
	}
}

// execute runs one command line. A command that ends the session sets done.
func (sh *shell) execute(ctx context.Context, line string) {
	// In a room, ":waves" is short for "emote waves".
	if sh.presence != nil && strings.HasPrefix(line, ":") {
		line = "emote " + strings.TrimPrefix(line, ":")
	}
	// execute parses the line only as far as it needs to find the command,
	// because the command decides how to parse what follows its name.
	args, err := splitCommand(line, 1)
	if err != nil {
		sh.fail(err)
		return
	}
	if len(args) == 0 {
		return
	}

	// Refresh the acting user once for this command, so that the admin check
	// below reads a current account without querying the database again. If the
	// member can no longer act, the shell disconnects them.
	if err := sh.refreshActor(ctx); err != nil {
		if errors.Is(err, service.ErrUserSuspended) {
			sh.addOutput("Your account is suspended.")
		} else {
			sh.fail(err)
		}
		sh.done = true
		return
	}

	cmd, ok := sh.lookupContextCommand(args[0])
	if !ok {
		sh.addOutput("Unknown command: " + args[0] + ". Type 'help' to list commands.")
		return
	}

	if !sh.commandAllowed(cmd) {
		sh.fail(service.ErrPermissionDenied)
		return
	}

	words := 1 // the number of words that name the command
	prefix := ""
	if len(cmd.Subcommands) > 0 {
		args, err = splitCommand(line, 2)
		if err != nil {
			sh.fail(err)
			return
		}
		if len(args) == 1 {
			sh.addOutput("Usage: " + cmd.Name + " <subcommand>. Type 'help " + cmd.Name + "' for details.")
			return
		}

		subcommand, found := lookupSubcommand(cmd, args[1])
		if !found {
			sh.addOutput("Unknown " + cmd.Name + " subcommand: " + args[1] + ". Type 'help " + cmd.Name + "' to list subcommands.")
			return
		}
		prefix = cmd.Name
		cmd = subcommand
		words = 2
	}

	limit := 0
	for i, arg := range cmd.Arguments {
		if arg.Rest {
			limit = words + i
		}
	}
	args, err = splitCommand(line, limit)
	if err != nil {
		sh.fail(err)
		return
	}
	cmdArgs := args[words:]

	if err := cmd.validateArgs(cmdArgs); err != nil {
		sh.addOutput("Error: " + err.Error())
		sh.addOutput("Usage: " + commandUsage(cmd, prefix))
		return
	}
	cmd.Handler(sh, ctx, cmdArgs)
}

func (sh *shell) listLocation(ctx context.Context, args []string) {
	target := sh.location
	if len(args) == 1 {
		resolved, err := sh.fs.Resolve(ctx, sh.location, args[0])
		if err != nil {
			sh.fail(err)
			return
		}
		target = resolved
	}

	children, err := sh.fs.Children(ctx, target)
	if err != nil {
		sh.fail(err)
		return
	}
	if len(children) == 0 {
		sh.addOutput("No entries.")
		return
	}
	for _, child := range children {
		name := child.name
		if isDirectory(child.object) {
			name += "/"
		}
		sh.addOutput(name)
	}
}

func (sh *shell) showCurrent(ctx context.Context) {
	sh.showLocation(ctx, nil)
}

func (sh *shell) showLocation(ctx context.Context, args []string) {
	target := sh.location
	if len(args) == 1 {
		resolved, err := sh.fs.Resolve(ctx, sh.location, args[0])
		if err != nil {
			sh.fail(err)
			return
		}
		target = resolved
	}

	object, ok := target.object.(displayable)
	if !ok {
		sh.addOutput(fmt.Sprintf("Nothing to show at %s.", target.Path()))
		return
	}
	content, err := object.Display(ctx, sh.fs)
	if err != nil {
		sh.fail(err)
		return
	}
	if strings.TrimSpace(content) == "" {
		sh.addOutput(fmt.Sprintf("No content to show at %s.", target.Path()))
		return
	}
	sh.addOutput(content)
}

func (sh *shell) changeDirectory(ctx context.Context, args []string) {
	target := "/"
	if len(args) > 0 {
		target = args[0]
	}
	node, err := sh.fs.Resolve(ctx, sh.location, target)
	if err != nil {
		sh.fail(err)
		return
	}
	sh.location = node
	before := sh.roomID
	sh.syncPresence(ctx)
	// Show a room that the member has just entered. presence is nil if the
	// member is not in a room, or if joining it failed.
	if sh.presence != nil && sh.roomID != before {
		sh.lookRoom(ctx)
	}
}
