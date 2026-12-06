package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/ssh"
	"github.com/charmbracelet/wish/bubbletea"
	"github.com/sector-f/ssh-cli-forum/internal/service"
)

type composeState int

const (
	composeNone composeState = iota
	composeNewTitle
	composeNewBody
	composeReplyBody
	composeDMSubject
	composeDMBody
	composeDMReplyBody
)

type sessionModel struct {
	ctx           context.Context
	users         service.UserSession
	boards        service.BoardSession
	world         service.WorldAccess
	conversations service.ConversationAccess
	user          service.User

	location       *pathNode
	filesystemRoot *pathNode
	input          textinput.Model
	output         []string
	printing       bool

	commandHistory []string
	historyIndex   int
	historyDraft   string

	compose          composeState
	draftTitle       string
	draftLines       []string
	draftThreadID    int
	draftDMRecipient string

	draftConversationID int

	worldRoomID     int
	worldEvents     <-chan service.WorldMessage
	worldCancel     func()
	worldGeneration uint64
	windowWidth     int
	windowHeight    int
}

var _ tea.Model = (*sessionModel)(nil)

func NewProgram(sess ssh.Session, userService service.UserService, boardService service.BoardService, permissionStore service.PermissionStore, worldService *service.WorldService, conversationService *service.ConversationService) (*tea.Program, error) {
	user, err := userService.GetUserByUsername(sess.Context(), sess.User())
	if err != nil {
		return nil, fmt.Errorf("load account: %w", err)
	}
	if err := service.ValidateAccountAccess(user.Role, user.Status); err != nil {
		return nil, err
	}
	m := newSessionModel(sess.Context(), user, userService, boardService, permissionStore, worldService, conversationService)
	// Deliberately omit WithAltScreen: this is a command-oriented terminal interface.
	return tea.NewProgram(m, tea.WithInput(sess), tea.WithOutput(sess)), nil
}

// newSessionModel builds the model for one signed-in member. Tests build it the
// same way, so they run the real services.
func newSessionModel(ctx context.Context, user service.User, userService service.UserService, boardService service.BoardService, permissionStore service.PermissionStore, worldService *service.WorldService, conversationService *service.ConversationService) *sessionModel {
	input := textinput.New()
	input.Prompt = user.Username + "@community:/> "
	input.Focus()
	input.CharLimit = 4096
	input.Width = 100

	appSession := service.NewSession(user.ID, userService, boardService, permissionStore)
	var worldAccess service.WorldAccess
	if worldService != nil {
		worldAccess = worldService.NewSession(user.ID)
	}
	var conversationAccess service.ConversationAccess
	if conversationService != nil {
		conversationAccess = conversationService.NewSession(user.ID)
	}
	filesystemRoot := &pathNode{object: rootDirectory{currentUsername: user.Username}}
	return &sessionModel{
		ctx: ctx, users: appSession, boards: appSession, world: worldAccess, conversations: conversationAccess, user: user,
		location: filesystemRoot, filesystemRoot: filesystemRoot, input: input,
		windowWidth: 80, windowHeight: 24,
		output: []string{
			"SSH Community",
			"-------------",
			"Welcome, " + user.Username + ".",
			"Type 'help' for available commands.",
			"",
			"Use 'ls' to list entries, 'cd' to navigate, and 'show' to display resource content.",
		},
	}
}

func Handler(userService service.UserService, boardService service.BoardService, permissionStore service.PermissionStore, worldService *service.WorldService, conversationService *service.ConversationService) bubbletea.ProgramHandler {
	return func(sess ssh.Session) *tea.Program {
		program, err := NewProgram(sess, userService, boardService, permissionStore, worldService, conversationService)
		if err != nil {
			_, _ = fmt.Fprintf(sess, "Unable to start forum session: %v\r\n", err)
			return nil
		}
		return program
	}
}

func (m *sessionModel) Init() tea.Cmd { return tea.Batch(textinput.Blink, m.drainOutput()) }

type worldEventMsg struct {
	generation uint64
	message    service.WorldMessage
	ok         bool
}

// outputFlushedMsg reports that the in-flight tea.Println batch has finished, so
// the next batch of buffered output may be printed. See drainOutput.
type outputFlushedMsg struct{}

func waitForWorldMessage(generation uint64, events <-chan service.WorldMessage) tea.Cmd {
	return func() tea.Msg {
		message, ok := <-events
		return worldEventMsg{generation: generation, message: message, ok: ok}
	}
}

func (m *sessionModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.windowWidth, m.windowHeight = msg.Width, msg.Height
		width := msg.Width - len(m.prompt()) - 1
		if width < 20 {
			width = 20
		}
		m.input.Width = width
		return m.withOutput(nil)

	case worldEventMsg:
		return m.withOutput(m.applyWorldEvent(msg))

	case outputFlushedMsg:
		m.printing = false
		return m.withOutput(nil)

	case tea.KeyMsg:
		switch msg.Type {
		case tea.KeyCtrlC:
			if m.compose != composeNone {
				m.cancelComposition()
				return m.withOutput(nil)
			}
			if m.worldCancel != nil {
				m.worldCancel()
				m.worldCancel = nil
			}
			return m, tea.Quit
		case tea.KeyUp:
			if m.compose == composeNone {
				m.previousCommand()
				return m.withOutput(nil)
			}
		case tea.KeyDown:
			if m.compose == composeNone {
				m.nextCommand()
				return m.withOutput(nil)
			}
		case tea.KeyTab:
			if m.compose == composeNone {
				m.completeInput()
				return m.withOutput(nil)
			}
		case tea.KeyEnter:
			line := m.input.Value()
			if m.compose == composeNone {
				m.recordCommand(line)
			}
			m.input.Reset()
			if m.compose != composeNone {
				m.handleComposition(line)
			} else {
				line = strings.TrimSpace(line)
				if line != "" {
					m.addOutput(m.prompt() + line)
					quit, cmd := m.execute(line)
					if quit {
						return m, tea.Sequence(m.takeOutput(), tea.Quit)
					}
					m.input.Prompt = m.currentPrompt()
					return m.withOutput(cmd)
				}
				m.addOutput(m.prompt())
			}
			m.input.Prompt = m.currentPrompt()
			return m.withOutput(nil)
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m.withOutput(cmd)
}

// applyWorldEvent records a world event for display and returns the command that
// waits for the next one, or nil when the event is stale or the subscription has
// ended. It is separate from Update so its formatting and sanitisation can be
// tested directly.
func (m *sessionModel) applyWorldEvent(msg worldEventMsg) tea.Cmd {
	if msg.generation != m.worldGeneration {
		return nil
	}
	if !msg.ok {
		// A subscription this terminal ended itself (syncWorldPresence) arrives
		// with a stale generation and was dropped above. One that closes at the
		// current generation while we are in a room means the room dropped us:
		// we may no longer enter it. Session shutdown also lands here; moving a
		// terminal that is going away is harmless.
		if m.worldRoomID != 0 {
			if node, ok := m.currentWorldRoomNode(); ok && node.Parent() != nil {
				m.location = node.Parent()
			}
			m.addOutput("You can no longer enter this room; you have been moved out.")
			m.input.Prompt = m.currentPrompt()
		}
		m.worldRoomID = 0
		m.worldEvents = nil
		m.worldCancel = nil
		return nil
	}
	// Strip control characters from the event text BEFORE it reaches addOutput.
	// addOutput splits on newlines, so a newline left in a message would become a
	// second output line with no "name:" prefix and let one member forge
	// another's line. This is not redundant with addOutput's own cleaning; do not
	// remove it.
	switch msg.message.Kind {
	case service.WorldEventEnter, service.WorldEventLeave:
		// Your own arrival and departure are implied by what you just did.
		if msg.message.UserID != m.user.ID {
			verb := "enters"
			if msg.message.Kind == service.WorldEventLeave {
				verb = "leaves"
			}
			m.addOutput("* " + cleanTerminalText(msg.message.Username) + " " + verb + ".")
		}
	default: // WorldEventSay
		m.addOutput(fmt.Sprintf("%s: %s", cleanTerminalText(msg.message.Username), cleanTerminalText(msg.message.Body)))
	}
	return waitForWorldMessage(m.worldGeneration, m.worldEvents)
}

// maxCommandHistory bounds the retained command history. It is the one
// per-session structure that would otherwise grow for as long as the session
// stays connected; like a shell's HISTSIZE, only the most recent entries are
// kept.
const maxCommandHistory = 1000

func (m *sessionModel) recordCommand(line string) {
	line = strings.TrimSpace(line)
	if line != "" && (len(m.commandHistory) == 0 || m.commandHistory[len(m.commandHistory)-1] != line) {
		m.commandHistory = append(m.commandHistory, line)
		if len(m.commandHistory) > maxCommandHistory {
			// Copy into a fresh slice so the oldest entries (and the larger
			// backing array) can be collected rather than retained.
			m.commandHistory = append([]string(nil), m.commandHistory[len(m.commandHistory)-maxCommandHistory:]...)
		}
	}
	m.historyIndex = len(m.commandHistory)
	m.historyDraft = ""
}

func (m *sessionModel) previousCommand() {
	if len(m.commandHistory) == 0 {
		return
	}
	if m.historyIndex == len(m.commandHistory) {
		m.historyDraft = m.input.Value()
	}
	if m.historyIndex > 0 {
		m.historyIndex--
		m.input.SetValue(m.commandHistory[m.historyIndex])
		m.input.CursorEnd()
	}
}

func (m *sessionModel) nextCommand() {
	if m.historyIndex >= len(m.commandHistory) {
		return
	}
	m.historyIndex++
	if m.historyIndex == len(m.commandHistory) {
		m.input.SetValue(m.historyDraft)
	} else {
		m.input.SetValue(m.commandHistory[m.historyIndex])
	}
	m.input.CursorEnd()
}

func (m *sessionModel) View() string {
	return m.input.View()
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

func (m *sessionModel) currentPrompt() string {
	switch m.compose {
	case composeNewTitle:
		return "Topic title: "
	case composeDMSubject:
		return "Subject: "
	case composeNewBody, composeReplyBody, composeDMBody, composeDMReplyBody:
		return "| "
	default:
		return m.prompt()
	}
}

func (m *sessionModel) addOutput(value string) {
	for _, line := range strings.Split(strings.TrimRight(value, "\n"), "\n") {
		// Forum content is untrusted terminal output. Strip control characters
		// so posts cannot inject ANSI escape sequences into SSH clients.
		line = cleanTerminalText(line)
		m.output = append(m.output, line)
	}
}

// withOutput pairs a command with a flush of everything addOutput buffered while
// handling the current message, so output reaches the terminal through
// tea.Println (and thus the scrollback buffer) rather than through View.
func (m *sessionModel) withOutput(cmd tea.Cmd) (tea.Model, tea.Cmd) {
	return m, tea.Batch(cmd, m.drainOutput())
}

// takeOutput returns a command that prints the buffered output lines above the
// input and clears the buffer, or nil when nothing is buffered. tea.Println
// writes with normal terminal output, so the lines enter the terminal's
// scrollback instead of being overwritten on the next redraw.
func (m *sessionModel) takeOutput() tea.Cmd {
	if len(m.output) == 0 {
		return nil
	}
	lines := strings.Join(m.output, "\n")
	m.output = nil
	return tea.Println(lines)
}

// drainOutput prints the buffered output, but at most one batch at a time. Each
// batch of lines is sent as a single tea.Println, and a new batch does not start
// until the previous one reports completion with outputFlushedMsg. This matters
// because Bubble Tea runs the command from every Update in its own goroutine
// (handleCommands), so two drains dispatched from separate Updates would race to
// deliver their printLineMessages and could print out of order — observable when
// many lines arrive back-to-back, e.g. a large paste. Holding to one in-flight
// batch keeps printing in buffer order. Returns nil when a batch is already in
// flight or nothing is buffered; the lines wait and the next drain prints them.
func (m *sessionModel) drainOutput() tea.Cmd {
	if m.printing {
		return nil
	}
	print := m.takeOutput()
	if print == nil {
		return nil
	}
	m.printing = true
	return tea.Sequence(print, func() tea.Msg { return outputFlushedMsg{} })
}

func (m *sessionModel) fail(err error) {
	if err != nil {
		m.addOutput("Error: " + err.Error())
	}
}

func (m *sessionModel) execute(line string) (bool, tea.Cmd) {
	args, err := splitCommand(line)
	if err != nil {
		m.fail(err)
		return false, nil
	}
	if len(args) == 0 {
		return false, nil
	}

	// Refresh the acting user once for this command so the capability checks
	// below read a current account without each hitting the database.
	m.refreshActor()

	cmd, ok := m.lookupContextCommand(args[0])
	if !ok {
		m.addOutput("Unknown command: " + args[0] + ". Type 'help' for commands.")
		return false, nil
	}

	// Authorize the command before inspecting its subcommands or arguments. This
	// keeps an unauthorized user from distinguishing a real subcommand from a
	// typo: "board list" and "board frobnicate" both report permission denied
	// rather than one of them leaking the set of valid subcommands.
	if !m.commandAllowed(cmd) {
		m.fail(service.ErrPermissionDenied)
		return false, nil
	}

	cmdArgs := args[1:]
	prefix := ""
	if len(cmd.Subcommands) > 0 {
		if len(cmdArgs) == 0 {
			m.addOutput("Usage: " + cmd.Name + " <subcommand>. Type 'help " + cmd.Name + "' for details.")
			return false, nil
		}

		subcommand, found := lookupSubcommand(cmd, cmdArgs[0])
		if !found {
			m.addOutput("Unknown " + cmd.Name + " subcommand: " + cmdArgs[0] + ". Type 'help " + cmd.Name + "' for commands.")
			return false, nil
		}
		prefix = cmd.Name
		cmd = subcommand
		cmdArgs = cmdArgs[1:]

		// A subcommand may require capabilities beyond its parent's; the parent
		// check above does not cover those.
		if !m.commandAllowed(cmd) {
			m.fail(service.ErrPermissionDenied)
			return false, nil
		}
	}

	if err := cmd.validateArgs(cmdArgs); err != nil {
		m.addOutput("Error: " + err.Error())
		m.addOutput("Usage: " + commandUsage(cmd, prefix))
		return false, nil
	}
	if cmd.Handler == nil {
		m.addOutput("Command is not available.")
		return false, nil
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
		if !m.commandAllowed(cmd, subcommand) {
			m.fail(service.ErrPermissionDenied)
			return
		}
		subcommand.Capabilities = combineCommandCapabilities(cmd, subcommand)
		m.writeCommandHelp(subcommand, cmd.Name)
		return
	}

	if len(cmd.Subcommands) > 0 {
		m.addOutput(cmd.Name + " — " + cmd.Description)
		m.addOutput("Usage: " + cmd.Name + " <subcommand>")
		if len(cmd.Capabilities) > 0 {
			m.addOutput("Permission: " + strings.Join(commandCapabilityNames(cmd.Capabilities), ", "))
		}
		m.addOutput("Subcommands:")
		for _, subcommand := range cmd.Subcommands {
			if !m.commandAllowed(cmd, subcommand) {
				continue
			}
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
					if !m.commandAllowed(cmd, subcommand) {
						continue
					}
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
	if len(cmd.Capabilities) > 0 {
		m.addOutput("Permission: " + strings.Join(commandCapabilityNames(cmd.Capabilities), ", "))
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

const recentTopicLimit = 100

func (m *sessionModel) listRecentTopics() {
	threads, err := m.boards.RecentThreads(m.ctx, recentTopicLimit)
	if err != nil {
		m.fail(err)
		return
	}
	if len(threads) == 0 {
		m.addOutput("No recent topics.")
		return
	}
	m.addOutput("RECENT ACTIVITY")
	m.addOutput("ID    TOPIC                                            REPLIES  LAST ACTIVITY")
	for _, thread := range threads {
		m.addOutput(fmt.Sprintf("%-4d  %-46s %7d  %s", thread.ID, truncate(thread.Title, 46), thread.ReplyCount, relativeTime(thread.LastActivityAt)))
		m.addOutput(fmt.Sprintf("      cd /boards/%s/%d", thread.BoardSlug, thread.ID))
	}
	m.addOutput("Use 'cd <path>' to open a topic.")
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

func (m *sessionModel) changeDirectory(args []string) tea.Cmd {
	target := "/"
	if len(args) > 0 {
		target = args[0]
	}
	node, err := m.filesystem().Resolve(m.currentLocation(), target)
	if err != nil {
		m.fail(err)
		return nil
	}
	m.location = node
	return m.syncWorldPresence()
}

func (m *sessionModel) startNewTopic() {
	currentBoard, ok := m.currentBoard()
	if !ok {
		m.addOutput("'new' is only available inside a board.")
		return
	}
	board, err := m.boards.GetBoardByID(m.ctx, currentBoard.id)
	if err != nil {
		m.fail(err)
		return
	}
	// Refuse before the member writes anything; the service checks again on save.
	if board.Status == service.BoardArchived {
		m.fail(service.ErrBoardArchived)
		return
	}
	if err := board.CanPost(m.user); err != nil {
		m.fail(err)
		return
	}
	m.compose = composeNewTitle
	m.draftLines = nil
	m.input.Prompt = m.currentPrompt()
	m.addOutput("Creating a topic. Enter /cancel at any prompt to abort.")
}

func (m *sessionModel) startReply() {
	thread, ok := m.currentTopic()
	if !ok {
		m.addOutput("'reply' is only available inside a topic.")
		return
	}
	if _, err := m.boards.GetThreadByID(m.ctx, thread.id); err != nil {
		m.fail(err)
		return
	}
	m.compose = composeReplyBody
	m.draftThreadID = thread.id
	m.draftLines = nil
	m.addOutput("Reply body. Enter a single '.' on a line to post; use /cancel to abort.")
	m.input.Prompt = m.currentPrompt()
}

func (m *sessionModel) handleComposition(line string) {
	if strings.TrimSpace(line) == "/cancel" {
		m.cancelComposition()
		return
	}
	switch m.compose {
	case composeNewTitle:
		if strings.TrimSpace(line) == "" {
			m.addOutput("A topic title is required.")
			return
		}
		m.draftTitle = strings.TrimSpace(line)
		m.compose = composeNewBody
		m.addOutput("Topic body. Enter a single '.' on a line to finish; use /cancel to abort.")
	case composeDMSubject:
		if strings.TrimSpace(line) == "" {
			m.addOutput("A subject is required.")
			return
		}
		m.draftTitle = strings.TrimSpace(line)
		m.compose = composeDMBody
		m.addOutput("Message body. Enter a single '.' on a line to send; use /cancel to abort.")
	case composeNewBody, composeReplyBody, composeDMBody, composeDMReplyBody:
		if line == "." {
			m.finishComposition()
			return
		}
		if line == ".." {
			line = "."
		}
		m.draftLines = append(m.draftLines, line)
		m.addOutput("| " + line)
	}
	m.input.Prompt = m.currentPrompt()
}

func (m *sessionModel) finishComposition() {
	body := strings.Join(m.draftLines, "\n")
	switch m.compose {
	case composeDMBody, composeDMReplyBody:
		m.finishDMComposition(body)
	case composeNewBody:
		board, ok := m.currentBoard()
		if !ok {
			m.fail(fmt.Errorf("new is only available inside a board"))
			break
		}
		threadID, err := m.boards.CreateThreadWithBody(m.ctx, m.draftTitle, body, board.id, m.user.ID)
		if err != nil {
			m.fail(err)
			break
		}
		if _, err := m.boards.GetThreadByID(m.ctx, threadID); err != nil {
			m.fail(err)
			break
		}
		m.addOutput(fmt.Sprintf("Topic created: #%d", threadID))
		target, err := m.filesystem().Resolve(m.currentLocation(), strconv.Itoa(threadID))
		if err != nil {
			m.fail(err)
			return
		}
		m.location = target
		m.showCurrent()
	case composeReplyBody:
		err := m.boards.CreateComment(m.ctx, m.draftThreadID, m.user.ID, body)
		if err != nil {
			m.fail(err)
		} else {
			m.addOutput("Reply posted.")
			m.showCurrent()
		}
	}
	m.resetComposition()
}

func (m *sessionModel) resetComposition() {
	m.compose, m.draftTitle, m.draftLines = composeNone, "", nil
	m.draftThreadID, m.draftDMRecipient, m.draftConversationID = 0, "", 0
	m.input.Prompt = m.currentPrompt()
}

func (m *sessionModel) cancelComposition() {
	m.addOutput("Cancelled.")
	m.resetComposition()
}

func (m *sessionModel) deleteOwnTopic(args []string) {
	id, err := m.targetID(args)
	if err != nil {
		m.fail(err)
		return
	}
	if err := m.boards.DeleteThread(m.ctx, id); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Topic deleted.")
	if current, ok := m.currentTopic(); ok && current.id == id {
		m.location = m.currentLocation().Parent()
	}
}

func (m *sessionModel) deleteOwnReply(args []string) {
	id, err := strconv.Atoi(args[0])
	if err != nil {
		m.addOutput("Invalid reply ID.")
		return
	}
	if err := m.boards.DeleteComment(m.ctx, id); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Reply deleted.")
}

func (m *sessionModel) targetID(args []string) (int, error) {
	if len(args) == 0 {
		if current, ok := m.currentTopic(); ok {
			return current.id, nil
		}
		return 0, fmt.Errorf("delete-topic requires a topic ID outside a topic location")
	}
	id, err := strconv.Atoi(args[0])
	if err != nil {
		return 0, fmt.Errorf("invalid topic ID %q", args[0])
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

func splitCommand(line string) ([]string, error) {
	tokens, err := tokenizeCommand(line, false)
	if err != nil {
		return nil, err
	}
	args := make([]string, len(tokens))
	for i, token := range tokens {
		args[i] = token.Value
	}
	return args, nil
}
