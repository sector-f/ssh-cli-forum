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
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/ergochat/readline"
	"github.com/sector-f/ssh-cli-forum/internal/service"
)

type shell struct {
	session *service.Session
	user    service.User
	// lastSeen is when the member was last here before this connection, or the
	// zero time if they have never been here.
	lastSeen time.Time

	// out receives command output, and events receives what other members do in
	// the room. In production, both writers are the readline instance, which
	// redraws the prompt under anything written while the member is typing. They
	// are separate writers so that a test can read a command's output without a
	// room event landing in the middle of it.
	out    io.Writer
	events io.Writer
	// readLine shows the prompt and returns what the member types. It returns an
	// error when the member presses Ctrl-C or Ctrl-D, or the connection ends.
	readLine func(prompt string) (string, error)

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

// Run serves one connection until the member exits or disconnects.
func Run(
	ctx context.Context,
	rl *readline.Instance,
	session *service.Session,
	user service.User,
	lastSeen time.Time,
	notices <-chan string,
) error {
	sh := newShell(session, user, lastSeen)
	sh.out, sh.events = rl, rl
	sh.readLine = func(prompt string) (string, error) {
		rl.SetPrompt(prompt)
		return rl.Readline()
	}

	// The completer needs the model, and the model needs the readline instance,
	// so Run installs the completer after both exist.
	cfg := rl.GetConfig()
	cfg.AutoComplete = completer{sh: sh, ctx: ctx}
	if err := rl.SetConfig(cfg); err != nil {
		return err
	}

	go sh.printNotices(notices)
	sh.serve(ctx, func(line string) { _ = rl.SaveToHistory(line) })
	return nil
}

// newShell builds the model for one signed-in member. Tests build it the
// same way, so they run the real services.
func newShell(session *service.Session, user service.User, lastSeen time.Time) *shell {
	root := &pathNode{object: rootDirectory{currentUsername: user.Username}}
	return &shell{
		session: session, user: user, lastSeen: lastSeen,
		out: io.Discard, events: io.Discard,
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
		if err != nil { // Ctrl-C, Ctrl-D, or the connection ended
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
	args, err := splitCommand(line)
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

	cmdArgs := args[1:]
	prefix := ""
	if len(cmd.Subcommands) > 0 {
		if len(cmdArgs) == 0 {
			sh.addOutput("Usage: " + cmd.Name + " <subcommand>. Type 'help " + cmd.Name + "' for details.")
			return
		}

		subcommand, found := lookupSubcommand(cmd, cmdArgs[0])
		if !found {
			sh.addOutput("Unknown " + cmd.Name + " subcommand: " + cmdArgs[0] + ". Type 'help " + cmd.Name + "' to list subcommands.")
			return
		}
		prefix = cmd.Name
		cmd = subcommand
		cmdArgs = cmdArgs[1:]
	}

	if err := cmd.validateArgs(cmdArgs); err != nil {
		sh.addOutput("Error: " + err.Error())
		sh.addOutput("Usage: " + commandUsage(cmd, prefix))
		return
	}
	cmd.Handler(sh, ctx, cmdArgs)
}

func (sh *shell) help(args []string) {
	if len(args) == 0 {
		contextCommands := sh.contextSpecificCommands()
		globalCommands := withoutShadowedCommands(commandRegistry(), contextCommands)
		sh.writeColumns(append(sh.commandRows(contextCommands), sh.commandRows(globalCommands)...))
		sh.addOutput("Use 'help <command>' for command details.")
		return
	}

	cmd, ok := sh.lookupAvailableCommand(args[0])
	if !ok {
		sh.addOutput("No help available for '" + args[0] + "'.")
		return
	}

	if len(args) == 2 {
		subcommand, found := lookupSubcommand(cmd, args[1])
		if !found {
			sh.addOutput("No help available for '" + cmd.Name + " " + args[1] + "'.")
			return
		}
		subcommand.AdminOnly = cmd.AdminOnly
		sh.writeCommandHelp(subcommand, cmd.Name)
		return
	}

	if len(cmd.Subcommands) > 0 {
		sh.addOutput(cmd.Name + ": " + strings.ToLower(cmd.Description[:1]) + cmd.Description[1:])
		sh.addOutput("Usage: " + cmd.Name + " <subcommand>")
		if cmd.AdminOnly {
			sh.addOutput("Administrators only.")
		}
		sh.addOutput("Subcommands:")
		var rows [][]string
		for _, subcommand := range cmd.Subcommands {
			rows = append(rows, []string{"  " + commandUsage(subcommand, cmd.Name), subcommand.Description})
		}
		sh.writeColumns(rows)
		return
	}

	sh.writeCommandHelp(cmd, "")
}

type commandGroup struct {
	name     string
	commands []command
}

// groupCommands groups commands by their Group field. It keeps the groups in
// the order in which they first appear in the command definitions, so the
// command definitions control the order of the help output.
func groupCommands(commands []command) []commandGroup {
	groups := make([]commandGroup, 0)
	indices := make(map[string]int)
	for _, cmd := range commands {
		index, ok := indices[cmd.Group]
		if !ok {
			index = len(groups)
			indices[cmd.Group] = index
			groups = append(groups, commandGroup{name: cmd.Group})
		}
		groups[index].commands = append(groups[index].commands, cmd)
	}
	return groups
}

func withoutShadowedCommands(commands, scopedCommands []command) []command {
	shadowed := make(map[string]struct{}, len(scopedCommands))
	for _, cmd := range scopedCommands {
		shadowed[strings.ToLower(cmd.Name)] = struct{}{}
	}
	result := make([]command, 0, len(commands))
	for _, cmd := range commands {
		if _, ok := shadowed[strings.ToLower(cmd.Name)]; ok {
			continue
		}
		result = append(result, cmd)
	}
	return result
}

// commandRows returns the help rows for the commands that the member may use.
// For each group, it returns a heading row with the group's name, one row with
// the usage and description of each command, and a blank row.
func (sh *shell) commandRows(commands []command) [][]string {
	var rows [][]string
	for _, group := range groupCommands(commands) {
		var entries [][]string
		for _, cmd := range group.commands {
			if !sh.commandAllowed(cmd) {
				continue
			}
			if len(cmd.Subcommands) > 0 {
				for _, subcommand := range cmd.Subcommands {
					entries = append(entries, []string{"  " + commandUsage(subcommand, cmd.Name), subcommand.Description})
				}
				continue
			}
			entries = append(entries, []string{"  " + commandUsage(cmd, ""), cmd.Description})
		}
		if len(entries) == 0 {
			continue
		}
		rows = append(rows, []string{group.name + ":"})
		rows = append(rows, entries...)
		rows = append(rows, []string{""})
	}
	return rows
}

func (sh *shell) writeCommandHelp(cmd command, prefix string) {
	sh.addOutput("Usage: " + commandUsage(cmd, prefix))
	sh.addOutput(cmd.Description)
	if len(cmd.Aliases) > 0 {
		sh.addOutput("Aliases: " + strings.Join(cmd.Aliases, ", "))
	}
	if cmd.AdminOnly {
		sh.addOutput("Administrators only.")
	}
	for _, arg := range cmd.Arguments {
		sh.addOutput(fmt.Sprintf("  %s: %s", arg.Name, arg.Description))
	}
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

const recentThreadLimit = 100

func (sh *shell) listRecentThreads(ctx context.Context) {
	threads, err := sh.session.RecentThreads(ctx, recentThreadLimit)
	if err != nil {
		sh.fail(err)
		return
	}
	if len(threads) == 0 {
		sh.addOutput("No recent threads.")
		return
	}
	sh.addOutput("RECENT ACTIVITY")
	rows := [][]string{{"ID", "BOARD", "THREAD", "REPLIES", "LAST ACTIVITY"}}
	for _, thread := range threads {
		rows = append(rows, []string{
			strconv.Itoa(thread.ID), thread.BoardSlug, truncate(thread.Title, 46),
			strconv.Itoa(thread.ReplyCount), relativeTime(thread.LastActivityAt),
		})
	}
	sh.writeColumns(rows)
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
	sh.syncPresence(ctx)
}

// ask prompts until the member enters something that validate accepts. ok is
// false if they cancel with /cancel or Ctrl-C.
func (sh *shell) ask(prompt, required string, validate func(string) error) (answer string, ok bool) {
	for {
		line, err := sh.readLine(prompt)
		line = strings.TrimSpace(line)
		if err != nil || line == "/cancel" {
			return "", false
		}
		if line == "" {
			sh.addOutput(required)
			continue
		}
		if err := validate(line); err != nil {
			sh.fail(err)
			continue
		}
		return line, true
	}
}

// readBody reads lines until the member enters a line that contains only ".".
// A line that contains only ".." stands for a literal ".". ok is false if the
// member entered /cancel or pressed Ctrl-C.
func (sh *shell) readBody() (body string, ok bool) {
	var lines []string
	for {
		line, err := sh.readLine("| ")
		if err != nil || strings.TrimSpace(line) == "/cancel" {
			return "", false
		}
		switch line {
		case ".":
			return strings.Join(lines, "\n"), true
		case "..":
			line = "."
		}
		lines = append(lines, line)
	}
}

func (sh *shell) startNewThread(ctx context.Context) {
	currentBoard, ok := sh.currentBoard()
	if !ok {
		sh.addOutput("'new' is only available inside a board.")
		return
	}
	// Refuse before the member writes anything. The service checks the
	// permission again when it saves the thread.
	if err := sh.session.CanCreateThread(ctx, currentBoard.id); err != nil {
		sh.fail(err)
		return
	}
	title, ok := sh.ask("Thread title: ", "A thread title is required.", service.ValidateTitle)
	if !ok {
		sh.addOutput("Cancelled.")
		return
	}
	sh.addOutput(composeHint("post"))
	body, ok := sh.readBody()
	if !ok {
		sh.addOutput("Cancelled.")
		return
	}
	threadID, err := sh.session.CreateThread(ctx, currentBoard.id, title, body)
	if err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput(fmt.Sprintf("Thread created: [%d]", threadID))
	target, err := sh.fs.Resolve(ctx, sh.location, strconv.Itoa(threadID))
	if err != nil {
		sh.fail(err)
		return
	}
	sh.location = target
	sh.showCurrent(ctx)
}

func (sh *shell) startReply(ctx context.Context) {
	thread, ok := sh.currentThread()
	if !ok {
		sh.addOutput("'reply' is only available inside a thread.")
		return
	}
	// Refuse before the member writes anything. The service checks the
	// permission again when it saves the reply.
	if err := sh.session.CanReply(ctx, thread.id); err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput(composeHint("post"))
	body, ok := sh.readBody()
	if !ok {
		sh.addOutput("Cancelled.")
		return
	}
	if err := sh.session.CreateReply(ctx, thread.id, body); err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput("Reply posted.")
	sh.showCurrent(ctx)
}

// composeHint tells the member how to finish writing. noun is "post" or
// "message".
func composeHint(noun string) string {
	return "Write your " + noun + ". End it with a line that contains only '.', or type /cancel to give up."
}

func (sh *shell) deleteOwnThread(ctx context.Context, args []string) {
	id, err := sh.targetID(args)
	if err != nil {
		sh.fail(err)
		return
	}
	if err := sh.session.DeleteThread(ctx, id); err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput("Thread deleted.")
	if current, ok := sh.currentThread(); ok && current.id == id {
		sh.location = sh.location.Parent()
	}
}

func (sh *shell) deleteOwnReply(ctx context.Context, args []string) {
	id, err := strconv.Atoi(args[0])
	if err != nil {
		sh.fail(fmt.Errorf("invalid reply number %q", args[0]))
		return
	}
	if err := sh.session.DeleteReply(ctx, id); err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput("Reply deleted.")
}

func (sh *shell) targetID(args []string) (int, error) {
	if len(args) == 0 {
		thread, _ := sh.currentThread()
		return thread.id, nil
	}
	id, err := strconv.Atoi(args[0])
	if err != nil {
		return 0, fmt.Errorf("invalid thread ID %q", args[0])
	}
	return id, nil
}

// truncate shortens s to at most max characters, ending in "..." if it was cut.
// It counts runes, so it never splits a multi-byte character.
func truncate(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max-3]) + "..."
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func relativeTime(t time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	default:
		return t.Format("2006-01-02")
	}
}

// splitCommand splits a command line into arguments. Single or double quotes
// group words, and inside quotes a backslash escapes the next character.
func splitCommand(line string) ([]string, error) {
	var args []string
	var current strings.Builder
	var quote rune
	started, escaped := false, false // started is true while an argument is open, even an empty one
	for _, r := range line {
		switch {
		case escaped:
			current.WriteRune(r)
			escaped = false
		case quote != 0:
			switch r {
			case '\\':
				escaped = true
			case quote:
				quote = 0
			default:
				current.WriteRune(r)
			}
		case unicode.IsSpace(r):
			if started {
				args = append(args, current.String())
				current.Reset()
				started = false
			}
		case r == '\'' || r == '"':
			started, quote = true, r
		default:
			started = true
			current.WriteRune(r)
		}
	}
	if escaped {
		current.WriteRune('\\')
	}
	if quote != 0 {
		return nil, errors.New("unterminated quoted argument")
	}
	if started {
		args = append(args, current.String())
	}
	return args, nil
}
