package tui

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

type sessionModel struct {
	ctx     context.Context
	session *service.Session
	user    service.User

	// out receives command output; events receives what other members do in the
	// room. Both are the readline instance in production, which redraws the
	// prompt under anything written while the member is typing. They are
	// separate so a test can read a command's output without a room event
	// landing in the middle of it.
	out    io.Writer
	events io.Writer
	// readLine shows the prompt and returns what the member types. It returns an
	// error when the member presses Ctrl-C or Ctrl-D, or the connection ends.
	readLine func(prompt string) (string, error)

	location       *pathNode
	filesystemRoot *pathNode

	roomID   int
	presence *service.Presence
	// watching is closed when the goroutine reading presence's events has
	// finished.
	watching chan struct{}
	// evicted holds the presence the room dropped. The goroutine reading events
	// sets it; the main loop acts on it, so only one goroutine moves location.
	evicted atomic.Pointer[service.Presence]
}

// Run serves one connection until the member exits or disconnects.
func Run(ctx context.Context, rl *readline.Instance, session *service.Session, user service.User) error {
	m := newSessionModel(ctx, session, user)
	m.out, m.events = rl, rl
	m.readLine = func(prompt string) (string, error) {
		rl.SetPrompt(prompt)
		return rl.Readline()
	}

	// The completer needs the model, and the model needs the readline instance,
	// so the completer is installed once both exist.
	cfg := rl.GetConfig()
	cfg.AutoComplete = completer{m}
	if err := rl.SetConfig(cfg); err != nil {
		return err
	}

	defer m.leaveRoom()
	m.serve(func(line string) { _ = rl.SaveToHistory(line) })
	return nil
}

// newSessionModel builds the model for one signed-in member. Tests build it the
// same way, so they run the real services.
func newSessionModel(ctx context.Context, session *service.Session, user service.User) *sessionModel {
	root := &pathNode{object: rootDirectory{currentUsername: user.Username}}
	return &sessionModel{
		ctx: ctx, session: session, user: user,
		out: io.Discard, events: io.Discard,
		location: root, filesystemRoot: root,
	}
}

// serve reads and runs commands until the member leaves. It saves each command
// to history, but never the text of a post being written.
func (m *sessionModel) serve(saveHistory func(string)) {
	m.addOutput("SSH Community")
	m.addOutput("-------------")
	m.addOutput("Welcome, " + m.user.Username + ".")
	m.addOutput("Type 'help' for available commands.")
	m.addOutput("")
	m.addOutput("Use 'ls' to list entries, 'cd' to navigate, and 'show' to display resource content.")

	for {
		m.moveOutOfEvictedRoom()
		line, err := m.readLine(m.prompt())
		if err != nil { // Ctrl-C, Ctrl-D, or the connection ended
			return
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		saveHistory(line)
		if m.execute(line) {
			return
		}
	}
}

// moveOutOfEvictedRoom moves the member out of a room that dropped them. The
// goroutine that noticed already told them why.
func (m *sessionModel) moveOutOfEvictedRoom() {
	evicted := m.evicted.Swap(nil)
	if evicted == nil || evicted != m.presence {
		return
	}
	if node, ok := m.currentRoomNode(); ok && node.Parent() != nil {
		m.location = node.Parent()
	}
	m.roomID = 0
	m.presence = nil
}

func cleanTerminalText(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, value)
}

func (m *sessionModel) prompt() string {
	return m.user.Username + "@community:" + m.currentLocation().Path() + "> "
}

// addOutput prints text, one line at a time.
func (m *sessionModel) addOutput(value string) {
	writeLines(m.out, value)
}

// writeLines prints each line of value to w.
func writeLines(w io.Writer, value string) {
	for _, line := range strings.Split(strings.TrimRight(value, "\n"), "\n") {
		// Forum content is untrusted terminal output. Strip control characters
		// so posts cannot inject ANSI escape sequences into SSH clients.
		fmt.Fprintln(w, cleanTerminalText(line))
	}
}

func (m *sessionModel) fail(err error) {
	if err != nil {
		m.addOutput("Error: " + err.Error())
	}
}

// execute runs one command line and reports whether the member asked to leave.
func (m *sessionModel) execute(line string) bool {
	args, err := splitCommand(line)
	if err != nil {
		m.fail(err)
		return false
	}
	if len(args) == 0 {
		return false
	}

	// Refresh the acting user once for this command so the admin check below
	// reads a current account without hitting the database again. A member who
	// can no longer act is disconnected.
	if err := m.refreshActor(); err != nil {
		if errors.Is(err, service.ErrUserSuspended) {
			m.addOutput("Your account is suspended.")
		} else {
			m.fail(err)
		}
		return true
	}

	cmd, ok := m.lookupContextCommand(args[0])
	if !ok {
		m.addOutput("Unknown command: " + args[0] + ". Type 'help' for commands.")
		return false
	}

	if !m.commandAllowed(cmd) {
		m.fail(service.ErrPermissionDenied)
		return false
	}

	cmdArgs := args[1:]
	prefix := ""
	if len(cmd.Subcommands) > 0 {
		if len(cmdArgs) == 0 {
			m.addOutput("Usage: " + cmd.Name + " <subcommand>. Type 'help " + cmd.Name + "' for details.")
			return false
		}

		subcommand, found := lookupSubcommand(cmd, cmdArgs[0])
		if !found {
			m.addOutput("Unknown " + cmd.Name + " subcommand: " + cmdArgs[0] + ". Type 'help " + cmd.Name + "' for commands.")
			return false
		}
		prefix = cmd.Name
		cmd = subcommand
		cmdArgs = cmdArgs[1:]
	}

	if err := cmd.validateArgs(cmdArgs); err != nil {
		m.addOutput("Error: " + err.Error())
		m.addOutput("Usage: " + commandUsage(cmd, prefix))
		return false
	}
	if cmd.Handler == nil {
		m.addOutput("Command is not available.")
		return false
	}
	return cmd.Handler(m, cmdArgs)
}

func (m *sessionModel) help(args []string) {
	if len(args) == 0 {
		contextCommands := m.contextSpecificCommands()
		globalCommands := withoutShadowedCommands(commandRegistry(), contextCommands)
		m.writeCommandGroups(contextCommands)
		m.writeCommandGroups(globalCommands)
		m.addOutput("Use 'help <command>' for command details.")
		return
	}

	cmd, ok := m.lookupAvailableCommand(args[0])
	if !ok {
		m.addOutput("No help available for '" + args[0] + "'.")
		return
	}

	if len(args) == 2 {
		subcommand, found := lookupSubcommand(cmd, args[1])
		if !found {
			m.addOutput("No help available for '" + cmd.Name + " " + args[1] + "'.")
			return
		}
		subcommand.AdminOnly = cmd.AdminOnly
		m.writeCommandHelp(subcommand, cmd.Name)
		return
	}

	if len(cmd.Subcommands) > 0 {
		m.addOutput(cmd.Name + " — " + cmd.Description)
		m.addOutput("Usage: " + cmd.Name + " <subcommand>")
		if cmd.AdminOnly {
			m.addOutput("Administrators only.")
		}
		m.addOutput("Subcommands:")
		for _, subcommand := range cmd.Subcommands {
			m.addOutput(fmt.Sprintf("  %-36s %s", commandUsage(subcommand, cmd.Name), subcommand.Description))
		}
		return
	}

	m.writeCommandHelp(cmd, "")
}

type commandGroup struct {
	name     string
	commands []command
}

// groupCommands preserves the order in which groups first appear in the
// command definitions. This keeps help ordering data-driven.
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

func (m *sessionModel) writeCommandGroups(commands []command) {
	for _, group := range groupCommands(commands) {
		var entries []string
		for _, cmd := range group.commands {
			if !m.commandAllowed(cmd) {
				continue
			}
			if len(cmd.Subcommands) > 0 {
				for _, subcommand := range cmd.Subcommands {
					entries = append(entries, fmt.Sprintf("  %-38s %s", commandUsage(subcommand, cmd.Name), subcommand.Description))
				}
				continue
			}
			entries = append(entries, fmt.Sprintf("  %-38s %s", commandUsage(cmd, ""), cmd.Description))
		}
		if len(entries) == 0 {
			continue
		}
		m.addOutput(group.name + ":")
		for _, entry := range entries {
			m.addOutput(entry)
		}
		m.addOutput("")
	}
}

func (m *sessionModel) writeCommandHelp(cmd command, prefix string) {
	m.addOutput("Usage: " + commandUsage(cmd, prefix))
	m.addOutput(cmd.Description)
	if len(cmd.Aliases) > 0 {
		m.addOutput("Aliases: " + strings.Join(cmd.Aliases, ", "))
	}
	if cmd.AdminOnly {
		m.addOutput("Administrators only.")
	}
	for _, arg := range cmd.Arguments {
		m.addOutput(fmt.Sprintf("  %s: %s", arg.Name, arg.Description))
	}
}

func (m *sessionModel) listLocation(args []string) {
	target := m.currentLocation()
	if len(args) == 1 {
		resolved, err := m.filesystem().Resolve(m.currentLocation(), args[0])
		if err != nil {
			m.fail(err)
			return
		}
		target = resolved
	}

	children, err := m.filesystem().Children(target)
	if err != nil {
		m.fail(err)
		return
	}
	if len(children) == 0 {
		m.addOutput("No entries.")
		return
	}
	for _, child := range children {
		name := child.name
		if isDirectory(child.object) {
			name += "/"
		}
		m.addOutput(name)
	}
}

const recentThreadLimit = 100

func (m *sessionModel) listRecentThreads() {
	threads, err := m.session.RecentThreads(m.ctx, recentThreadLimit)
	if err != nil {
		m.fail(err)
		return
	}
	if len(threads) == 0 {
		m.addOutput("No recent threads.")
		return
	}
	m.addOutput("RECENT ACTIVITY")
	m.addOutput("ID    THREAD                                         REPLIES  LAST ACTIVITY")
	for _, thread := range threads {
		m.addOutput(fmt.Sprintf("%-4d  %-46s %7d  %s", thread.ID, truncate(thread.Title, 46), thread.ReplyCount, relativeTime(thread.LastActivityAt)))
		m.addOutput(fmt.Sprintf("      cd /boards/%s/%d", thread.BoardSlug, thread.ID))
	}
	m.addOutput("Use 'cd <path>' to open a thread.")
}

func (m *sessionModel) showCurrent() {
	m.showLocation(nil)
}

func (m *sessionModel) showLocation(args []string) {
	target := m.currentLocation()
	if len(args) == 1 {
		resolved, err := m.filesystem().Resolve(m.currentLocation(), args[0])
		if err != nil {
			m.fail(err)
			return
		}
		target = resolved
	}

	object, ok := target.object.(displayable)
	if !ok {
		m.addOutput(fmt.Sprintf("Nothing to show at %s.", target.Path()))
		return
	}
	content, err := object.Display(m.filesystem())
	if err != nil {
		m.fail(err)
		return
	}
	if strings.TrimSpace(content) == "" {
		m.addOutput(fmt.Sprintf("No content to show at %s.", target.Path()))
		return
	}
	m.addOutput(content)
}

func (m *sessionModel) changeDirectory(args []string) {
	target := "/"
	if len(args) > 0 {
		target = args[0]
	}
	node, err := m.filesystem().Resolve(m.currentLocation(), target)
	if err != nil {
		m.fail(err)
		return
	}
	m.location = node
	m.syncPresence()
}

// ask prompts until the member enters something. ok is false if they cancel
// with /cancel or Ctrl-C.
func (m *sessionModel) ask(prompt, required string) (answer string, ok bool) {
	for {
		line, err := m.readLine(prompt)
		line = strings.TrimSpace(line)
		if err != nil || line == "/cancel" {
			return "", false
		}
		if line != "" {
			return line, true
		}
		m.addOutput(required)
	}
}

// readBody reads lines until "." alone. ".." stands for a literal ".". ok is
// false if the member entered /cancel or pressed Ctrl-C.
func (m *sessionModel) readBody() (body string, ok bool) {
	var lines []string
	for {
		line, err := m.readLine("| ")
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

func (m *sessionModel) startNewThread() {
	currentBoard, ok := m.currentBoard()
	if !ok {
		m.addOutput("'new' is only available inside a board.")
		return
	}
	// Refuse before the member writes anything; the service checks again on save.
	if err := m.session.CanCreateThread(m.ctx, currentBoard.id); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Creating a thread. Enter /cancel at any prompt to abort.")
	title, ok := m.ask("Thread title: ", "A thread title is required.")
	if !ok {
		m.addOutput("Cancelled.")
		return
	}
	m.addOutput("Thread body. Enter a single '.' on a line to finish; use /cancel to abort.")
	body, ok := m.readBody()
	if !ok {
		m.addOutput("Cancelled.")
		return
	}
	threadID, err := m.session.CreateThread(m.ctx, currentBoard.id, title, body)
	if err != nil {
		m.fail(err)
		return
	}
	m.addOutput(fmt.Sprintf("Thread created: #%d", threadID))
	target, err := m.filesystem().Resolve(m.currentLocation(), strconv.Itoa(threadID))
	if err != nil {
		m.fail(err)
		return
	}
	m.location = target
	m.showCurrent()
}

func (m *sessionModel) startReply() {
	thread, ok := m.currentThread()
	if !ok {
		m.addOutput("'reply' is only available inside a thread.")
		return
	}
	// Refuse before the member writes anything; the service checks again on save.
	if err := m.session.CanReply(m.ctx, thread.id); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Reply body. Enter a single '.' on a line to post; use /cancel to abort.")
	body, ok := m.readBody()
	if !ok {
		m.addOutput("Cancelled.")
		return
	}
	if err := m.session.CreateReply(m.ctx, thread.id, body); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Reply posted.")
	m.showCurrent()
}

func (m *sessionModel) deleteOwnThread(args []string) {
	id, err := m.targetID(args)
	if err != nil {
		m.fail(err)
		return
	}
	if err := m.session.DeleteThread(m.ctx, id); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Thread deleted.")
	if current, ok := m.currentThread(); ok && current.id == id {
		m.location = m.currentLocation().Parent()
	}
}

func (m *sessionModel) deleteOwnReply(args []string) {
	id, err := strconv.Atoi(args[0])
	if err != nil {
		m.addOutput("Invalid reply ID.")
		return
	}
	if err := m.session.DeleteReply(m.ctx, id); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Reply deleted.")
}

func (m *sessionModel) targetID(args []string) (int, error) {
	if len(args) == 0 {
		if current, ok := m.currentThread(); ok {
			return current.id, nil
		}
		return 0, fmt.Errorf("delete-thread requires a thread ID outside a thread location")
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
	started, escaped := false, false // started: an argument is open, even if empty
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
