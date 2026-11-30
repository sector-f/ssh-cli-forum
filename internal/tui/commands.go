package tui

import (
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// commandArgument declares one positional argument of a command. A command's
// []commandArgument is the single source of truth for its usage text, its
// tab-completion, and its argument-count validation, so adding a command means
// describing its arguments here and nothing else.
type commandArgument struct {
	Name        string
	Description string
	Optional    bool
	Variadic    bool
	Completer   completionProvider
}

type commandHandler func(*sessionModel, []string) (bool, tea.Cmd)

type command struct {
	Name         string
	Aliases      []string
	Description  string
	Group        string
	Capabilities []service.Capability
	Arguments    []commandArgument
	Subcommands  []command
	Handler      commandHandler
}

// argument declares a required single-value argument.
func argument(name, description string) commandArgument {
	return commandArgument{Name: name, Description: description}
}

// optionalArgument declares an optional single-value argument. Optional
// arguments must follow all required ones.
func optionalArgument(name, description string) commandArgument {
	return commandArgument{Name: name, Description: description, Optional: true}
}

// variadicArgument declares a required argument that takes one or more values.
// It must be the last argument.
func variadicArgument(name, description string) commandArgument {
	return commandArgument{Name: name, Description: description, Variadic: true}
}

// optionalVariadicArgument declares a trailing argument that takes zero or more
// values. It must be the last argument.
func optionalVariadicArgument(name, description string) commandArgument {
	return commandArgument{Name: name, Description: description, Optional: true, Variadic: true}
}

// completedBy attaches a tab-completion provider to an argument, so an argument
// carries its own completion alongside its name and arity.
func (a commandArgument) completedBy(provider completionProvider) commandArgument {
	a.Completer = provider
	return a
}

func commandCall(fn func(*sessionModel, []string)) commandHandler {
	return func(m *sessionModel, args []string) (bool, tea.Cmd) {
		fn(m, args)
		return false, nil
	}
}

func commandCallNoArgs(fn func(*sessionModel)) commandHandler {
	return func(m *sessionModel, _ []string) (bool, tea.Cmd) {
		fn(m)
		return false, nil
	}
}

func commandRegistry() []command {
	return []command{
		{
			Name: "help", Aliases: []string{"?"}, Group: "General",
			Description: "Show available commands or detailed help for a command.",
			Arguments: []commandArgument{
				optionalArgument("command", "Command or topic to describe (try 'help scripting').").completedBy(completeHelpSubjects),
				optionalArgument("subcommand", "Subcommand to describe."),
			},
			Handler: commandCall(func(m *sessionModel, args []string) { m.help(args) }),
		},
		{
			Name: "notices", Group: "General",
			Description: "Show new notices about your scripts (for example one that was switched off).",
			Handler:     commandCallNoArgs(func(m *sessionModel) { m.showNotices() }),
		},
		{
			Name: "pwd", Group: "Navigation", Description: "Show the current location.",
			Handler: commandCallNoArgs(func(m *sessionModel) { m.addOutput(m.currentLocation().Path()) }),
		},
		{
			Name: "ls", Group: "Navigation", Description: "List immediate entries in a directory.",
			Arguments: []commandArgument{optionalArgument("path", "Location to list.").completedBy(completeFilesystemPaths)},
			Handler:   commandCall(func(m *sessionModel, args []string) { m.listLocation(args) }),
		},
		{
			Name: "cd", Group: "Navigation", Description: "Change the current location.",
			Arguments: []commandArgument{argument("path", "Destination; use .. for the parent location.").completedBy(completeFilesystemPaths)},
			Handler:   func(m *sessionModel, args []string) (bool, tea.Cmd) { return false, m.changeDirectory(args) },
		},
		{
			Name: "show", Group: "Navigation", Description: "Display content for the current resource or a path.",
			Arguments: []commandArgument{optionalArgument("path", "Location to display; defaults to the current location.").completedBy(completeFilesystemPaths)},
			Handler:   commandCall(func(m *sessionModel, args []string) { m.showLocation(args) }),
		},
		{
			Name: "recent", Group: "Navigation", Description: "List recently active topics.",
			Handler: commandCallNoArgs(func(m *sessionModel) { m.listRecentTopics() }),
		},
		{
			Name: "whoami", Group: "General", Description: "Show your account name, role, and status.",
			Handler: commandCallNoArgs(func(m *sessionModel) {
				m.addOutput(fmt.Sprintf("%s (role: %s, status: %s)", m.user.Username, m.user.Role, m.user.Status))
			}),
		},
		{
			Name: "delete-topic", Group: "Posting", Description: "Delete a topic you authored by ID.",
			Arguments: []commandArgument{argument("topic-id", "Topic to delete.").completedBy(completeRecentTopicIDs)},
			Handler:   commandCall(func(m *sessionModel, args []string) { m.deleteOwnTopic(args) }),
		},
		{
			Name: "board", Group: "Administration", Capabilities: []service.Capability{service.CapabilityAdmin},
			Description: "Manage forum boards.",
			Subcommands: []command{
				{Name: "list", Description: "List boards.", Handler: commandCallNoArgs(func(m *sessionModel) { m.listAdminBoards() })},
				{Name: "create", Description: "Create a board.", Arguments: []commandArgument{argument("slug", "Unique board slug."), argument("name", "Display name."), optionalVariadicArgument("description", "Board description.")}, Handler: commandCall(func(m *sessionModel, args []string) { m.createAdminBoard(args) })},
				{Name: "archive", Description: "Archive a board.", Arguments: []commandArgument{argument("slug", "Board slug.").completedBy(completeDirectory("/boards"))}, Handler: commandCall(func(m *sessionModel, args []string) { m.setAdminBoardStatus(args, service.BoardArchived) })},
			},
		},
		{
			Name: "invite", Group: "Administration", Capabilities: []service.Capability{service.CapabilityAdmin},
			Description: "Manage member invitations.",
			Subcommands: []command{
				{Name: "create", Description: "Create an invitation code.", Arguments: []commandArgument{optionalArgument("duration", "Validity period, such as 168h.")}, Handler: commandCall(func(m *sessionModel, args []string) { m.createAdminInvite(args) })},
				{Name: "list", Description: "List invitation codes and their status.", Handler: commandCallNoArgs(func(m *sessionModel) { m.listAdminInvites() })},
				{Name: "revoke", Description: "Revoke an unused invitation code.", Arguments: []commandArgument{argument("code", "Invitation code.").completedBy(completeActiveInviteCodes)}, Handler: commandCall(func(m *sessionModel, args []string) { m.revokeAdminInvite(args) })},
			},
		},
		{
			Name: "script-admin", Group: "Administration", Capabilities: []service.Capability{service.CapabilityAdmin},
			Description: "Moderate world scripting.",
			Subcommands: []command{
				{Name: "list", Description: "List every scripted room and item.", Handler: commandCallNoArgs(func(m *sessionModel) { m.listScriptedObjects() })},
				{Name: "status", Description: "Show whether scripting is switched on.", Handler: commandCallNoArgs(func(m *sessionModel) { m.scriptingStatus() })},
				{Name: "on", Description: "Switch scripting on for the whole server.", Handler: commandCallNoArgs(func(m *sessionModel) { m.setScriptingEnabled(true) })},
				{Name: "off", Description: "Switch scripting off for the whole server.", Handler: commandCallNoArgs(func(m *sessionModel) { m.setScriptingEnabled(false) })},
				{
					Name: "disable", Description: "Switch off one script and tell its author.",
					Arguments: []commandArgument{
						argument("target", "A room (room-slug) or an item (room-slug/item-slug)."),
						optionalVariadicArgument("reason", "Why; shown to the author."),
					},
					Handler: commandCall(func(m *sessionModel, args []string) { m.disableScriptAsAdmin(args) }),
				},
				{
					Name: "ban", Description: "Suspend a member's scripting and switch off their scripts.",
					Arguments: []commandArgument{
						argument("user", "Member to suspend.").completedBy(completeDirectory("/users")),
						optionalVariadicArgument("reason", "Why; shown to the member."),
					},
					Handler: commandCall(func(m *sessionModel, args []string) { m.banScripter(args) }),
				},
				{
					Name: "unban", Description: "Lift a suspension (their scripts stay off until they enable them).",
					Arguments: []commandArgument{argument("user", "Member to allow again.").completedBy(completeDirectory("/users"))},
					Handler:   commandCall(func(m *sessionModel, args []string) { m.unbanScripter(args) }),
				},
				{Name: "bans", Description: "List the members whose scripting is suspended.", Handler: commandCallNoArgs(func(m *sessionModel) { m.listScriptBans() })},
			},
		},
		{
			Name: "users", Group: "Administration", Capabilities: []service.Capability{service.CapabilityAdmin},
			Description: "List registered members.",
			Handler:     commandCallNoArgs(func(m *sessionModel) { m.listUsers() }),
		},
		{
			Name: "user", Group: "Administration", Capabilities: []service.Capability{service.CapabilityAdmin},
			Description: "Manage member account status.",
			Subcommands: []command{
				{Name: "suspend", Description: "Suspend a member account.", Arguments: []commandArgument{argument("username", "Member to suspend.").completedBy(completeDirectory("/users"))}, Handler: commandCall(func(m *sessionModel, args []string) { m.setAdminUserStatus(args, service.StatusSuspended) })},
				{Name: "activate", Description: "Activate a suspended member account.", Arguments: []commandArgument{argument("username", "Member to activate.").completedBy(completeDirectory("/users"))}, Handler: commandCall(func(m *sessionModel, args []string) { m.setAdminUserStatus(args, service.StatusActive) })},
			},
		},
		{
			Name: "exit", Aliases: []string{"quit"}, Group: "General",
			Description: "Disconnect from the SSH session.",
			Handler: func(m *sessionModel, _ []string) (bool, tea.Cmd) {
				m.addOutput("Disconnecting.")
				return true, nil
			},
		},
	}
}

func boardCommands() []command {
	return []command{
		{
			Name: "new", Group: "Board", Description: "Create a topic in the current board.",
			Handler: commandCallNoArgs(func(m *sessionModel) { m.startNewTopic() }),
		},
	}
}

func threadCommands() []command {
	return []command{
		{
			Name: "reply", Group: "Topic", Description: "Reply to the current topic.",
			Handler: commandCallNoArgs(func(m *sessionModel) { m.startReply() }),
		},
		{
			Name: "delete-topic", Group: "Topic", Description: "Delete the current topic or another topic by ID.",
			Arguments: []commandArgument{optionalArgument("topic-id", "Topic to delete; defaults to the current topic.").completedBy(completeRecentTopicIDs)},
			Handler:   commandCall(func(m *sessionModel, args []string) { m.deleteOwnTopic(args) }),
		},
		{
			Name: "delete-reply", Group: "Topic", Description: "Delete a reply you authored.",
			Arguments: []commandArgument{argument("reply-id", "Reply to delete.")},
			Handler:   commandCall(func(m *sessionModel, args []string) { m.deleteOwnReply(args) }),
		},
	}
}

func lookupSubcommand(parent command, name string) (command, bool) {
	name = strings.ToLower(name)
	for _, candidate := range parent.Subcommands {
		if strings.EqualFold(candidate.Name, name) {
			return candidate, true
		}
	}
	return command{}, false
}

// refreshActor reloads the acting user's account so that role changes and
// account suspensions take effect within an existing session. It is called once
// at each command-handling entry point (execute, completeInput) before
// consulting commandAllowed, which keeps the capability checks that follow to a
// single database read per command run or completion request, rather than one
// per command inspected. A failed refresh clears the cached role and status so
// every subsequent capability check fails closed; the actor's ID is preserved.
func (m *sessionModel) refreshActor() {
	if m.users == nil {
		return
	}
	current, err := service.ResolveActor(m.ctx, m.users, m.user.ID)
	if err != nil {
		m.user.Role = ""
		m.user.Status = ""
		return
	}
	m.user = current
}

// commandAllowed reports whether the acting user may use every given command. It
// is a pure check over the already-refreshed account: it performs no I/O and
// does not mutate the session, so it is safe to call repeatedly while listing or
// completing commands. Any recognized account may run a command that requires no
// capability; an unknown or cleared role (such as the one left by a failed
// refresh) is denied outright.
func (m *sessionModel) commandAllowed(commands ...command) bool {
	if service.ValidateUserRole(m.user.Role) != nil {
		return false
	}
	for _, cmd := range commands {
		for _, capability := range cmd.Capabilities {
			if !m.user.HasCapability(capability) {
				return false
			}
		}
	}
	return true
}

func combineCommandCapabilities(commands ...command) []service.Capability {
	var capabilities []service.Capability
	seen := make(map[service.Capability]struct{})
	for _, cmd := range commands {
		for _, capability := range cmd.Capabilities {
			if _, ok := seen[capability]; ok {
				continue
			}
			seen[capability] = struct{}{}
			capabilities = append(capabilities, capability)
		}
	}
	return capabilities
}

func commandCapabilityNames(capabilities []service.Capability) []string {
	names := make([]string, 0, len(capabilities))
	for _, capability := range capabilities {
		switch capability {
		case service.CapabilityAdmin:
			names = append(names, "administrator")
		default:
			names = append(names, string(capability))
		}
	}
	return names
}

// contextSpecificCommands returns commands supplied by the current location
// and any ancestors that explicitly propagate commands to their children.
func (m *sessionModel) contextSpecificCommands() []command {
	var commands []command
	var ancestors []*pathNode
	for node := m.currentLocation().Parent(); node != nil; node = node.Parent() {
		ancestors = append(ancestors, node)
	}
	for i := len(ancestors) - 1; i >= 0; i-- {
		if provider, ok := ancestors[i].object.(inheritedCommandProvider); ok {
			commands = mergeScopedCommands(commands, provider.InheritedCommands())
		}
	}
	return mergeScopedCommands(commands, m.currentLocation().object.Commands())
}

func (m *sessionModel) contextCommands() []command {
	return mergeScopedCommands(commandRegistry(), m.contextSpecificCommands())
}

func mergeScopedCommands(commands, scopedCommands []command) []command {
	for _, scoped := range scopedCommands {
		replaced := false
		for i := range commands {
			if strings.EqualFold(commands[i].Name, scoped.Name) {
				commands[i] = scoped
				replaced = true
				break
			}
		}
		if !replaced {
			commands = append(commands, scoped)
		}
	}
	return commands
}

func (m *sessionModel) availableCommands() []command {
	commands := m.contextCommands()
	visible := make([]command, 0, len(commands))
	for _, candidate := range commands {
		if m.commandAllowed(candidate) {
			visible = append(visible, candidate)
		}
	}
	return visible
}

// lookupCommand returns the command in commands whose name or alias matches
// name, case-insensitively.
func lookupCommand(commands []command, name string) (command, bool) {
	for _, candidate := range commands {
		if strings.EqualFold(candidate.Name, name) {
			return candidate, true
		}
		for _, alias := range candidate.Aliases {
			if strings.EqualFold(alias, name) {
				return candidate, true
			}
		}
	}
	return command{}, false
}

// lookupContextCommand resolves over every command in scope, so a command the
// user lacks capabilities for still resolves (execute then reports permission
// denied) rather than looking like a typo.
func (m *sessionModel) lookupContextCommand(name string) (command, bool) {
	return lookupCommand(m.contextCommands(), name)
}

// lookupAvailableCommand resolves only over commands the user may run, so one
// they lack capabilities for is simply absent.
func (m *sessionModel) lookupAvailableCommand(name string) (command, bool) {
	return lookupCommand(m.availableCommands(), name)
}

func commandNamesForContext(m *sessionModel) []string {
	var names []string
	for _, candidate := range m.availableCommands() {
		names = append(names, candidate.Name)
		names = append(names, candidate.Aliases...)
	}
	return names
}

var (
	errTooFewArguments  = errors.New("not enough arguments")
	errTooManyArguments = errors.New("too many arguments")
)

// validateArgs checks the given positional arguments against the command's
// declared Arguments — the one place its arity is specified. Required (non-
// optional) arguments set the minimum; a trailing variadic argument removes the
// maximum. The accompanying usage line (printed by the dispatcher) shows the
// expected shape, so the error only needs to say which way the count is wrong.
func (c command) validateArgs(args []string) error {
	required := 0
	for _, arg := range c.Arguments {
		if !arg.Optional {
			required++
		}
	}
	acceptsExtra := len(c.Arguments) > 0 && c.Arguments[len(c.Arguments)-1].Variadic
	switch {
	case len(args) < required:
		return errTooFewArguments
	case !acceptsExtra && len(args) > len(c.Arguments):
		return errTooManyArguments
	default:
		return nil
	}
}

func commandUsage(cmd command, prefix string) string {
	name := cmd.Name
	if prefix != "" {
		name = prefix + " " + name
	}
	var parts []string
	for _, arg := range cmd.Arguments {
		value := arg.Name
		if arg.Variadic {
			value += "..."
		}
		if arg.Optional {
			value = "[" + value + "]"
		} else {
			value = "<" + value + ">"
		}
		parts = append(parts, value)
	}
	if len(parts) > 0 {
		name += " " + strings.Join(parts, " ")
	}
	return name
}
