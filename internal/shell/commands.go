package shell

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// commandArgument is one positional argument. Usage text, tab completion and
// argument-count checks are all built from a command's Arguments.
type commandArgument struct {
	Name        string
	Description string
	Optional    bool
	Variadic    bool
	Completer   completionProvider
	// CompleteIf, when set, limits completion to lines whose earlier arguments
	// satisfy it.
	CompleteIf func(preceding []string) bool
}

// completedOnlyIf restricts an argument's completion to lines whose earlier
// arguments satisfy condition, as described for CompleteIf.
func (a commandArgument) completedOnlyIf(condition func(preceding []string) bool) commandArgument {
	a.CompleteIf = condition
	return a
}

// A commandHandler runs a command.
type commandHandler func(*shell, context.Context, []string)

type command struct {
	Name        string
	Aliases     []string
	Description string
	Group       string
	AdminOnly   bool
	Arguments   []commandArgument
	Subcommands []command
	Handler     commandHandler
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

func commandRegistry() []command {
	return []command{
		{
			Name:        "help",
			Aliases:     []string{"?"},
			Group:       "General",
			Description: "Show available commands or detailed help for a command.",
			Arguments: []commandArgument{
				optionalArgument("command", "Command to describe.").completedBy(completeCommandNames),
				optionalArgument("subcommand", "Subcommand to describe.").completedBy(completeHelpSubcommands),
			},
			Handler: func(sh *shell, _ context.Context, args []string) { sh.help(args) },
		},
		{
			Name:        "pwd",
			Group:       "Navigation",
			Description: "Print the path you are at.",
			Handler:     func(sh *shell, _ context.Context, _ []string) { sh.addOutput(sh.location.Path()) },
		},
		{
			Name:        "ls",
			Group:       "Navigation",
			Description: "List what is in the current directory, or in path.",
			Arguments: []commandArgument{
				optionalArgument("path", "Directory to list, or the current directory if omitted.").
					completedBy(completeFilesystemPaths),
			},
			Handler: (*shell).listLocation,
		},
		{
			Name:        "cd",
			Group:       "Navigation",
			Description: "Go to path, or to / if no path is given.",
			Arguments: []commandArgument{
				optionalArgument("path", "Where to go. Use .. for the parent directory.").
					completedBy(completeFilesystemPaths),
			},
			Handler: (*shell).changeDirectory,
		},
		{
			Name:  "show",
			Group: "Navigation",
			Description: "Display the board, thread, room, or profile at path, " +
				"or at the current location if no path is given.",
			Arguments: []commandArgument{
				optionalArgument("path", "What to display, or the current location if omitted.").
					completedBy(completeFilesystemPaths),
			},
			Handler: (*shell).showLocation,
		},
		{
			Name:        "recent",
			Group:       "Navigation",
			Description: "List recently active threads.",
			Handler:     func(sh *shell, ctx context.Context, _ []string) { sh.listRecentThreads(ctx) },
		},
		{
			Name:        "whoami",
			Group:       "General",
			Description: "Show who you're signed in as.",
			Handler: func(sh *shell, _ context.Context, _ []string) {
				sh.addOutput(fmt.Sprintf("%s (%s)", sh.user.Username, sh.user.Role))
			},
		},
		{
			Name:        "who",
			Group:       "General",
			Description: "List the connected members and where they are.",
			Handler:     func(sh *shell, ctx context.Context, _ []string) { sh.who(ctx) },
		},
		{
			Name:        "config",
			Group:       "General",
			Description: "Change your settings.",
			Subcommands: []command{
				{
					Name:        "show",
					Description: "Show your settings.",
					Handler:     func(sh *shell, _ context.Context, _ []string) { sh.showSettings() },
				},
				{
					Name:        "timezone",
					Description: "Choose the time zone that times are shown in.",
					Arguments: []commandArgument{
						argument("zone", "A name such as America/New_York, Europe/London or UTC."),
					},
					Handler: (*shell).setTimezone,
				},
				{
					Name:        "bio",
					Description: "Write the bio others see on your profile.",
					Handler:     func(sh *shell, ctx context.Context, _ []string) { sh.writeBio(ctx) },
				},
			},
		},
		{
			Name:        "msg",
			Group:       "Messages",
			Description: "Start a private conversation with a member.",
			Arguments: []commandArgument{
				argument("username", "Member to message.").completedBy(completeDirectory("/users")),
			},
			Handler: (*shell).startConversation,
		},
		{
			Name:        "delete-thread",
			Group:       "Posting",
			Description: "Delete a thread you started.",
			Arguments: []commandArgument{
				argument("thread-id", "Thread to delete.").completedBy(completeRecentThreadIDs),
			},
			Handler: (*shell).deleteOwnThread,
		},
		{
			Name:        "access",
			Group:       "Permissions",
			Description: "Show or change who may do what at this location.",
			Arguments: []commandArgument{
				optionalArgument("permission", "Permission to change. Omit it to show every permission.").
					completedBy(completePermissionKeys),
				optionalArgument("audience", "everyone | nobody | only | everyone-except").
					completedBy(completeAudienceWords),
				optionalVariadicArgument("users", "Members to name after only or everyone-except.").
					completedBy(completeDirectory("/users")).
					completedOnlyIf(followsListAudience),
			},
			Handler: (*shell).access,
		},
		{
			Name:        "board",
			Group:       "Administration",
			AdminOnly:   true,
			Description: "Manage boards.",
			Subcommands: []command{
				{
					Name:        "create",
					Description: "Create a board.",
					Arguments: []commandArgument{
						argument("slug", "Unique board slug."),
						argument("name", "Display name."),
						optionalVariadicArgument("description", "Board description."),
					},
					Handler: (*shell).createAdminBoard,
				},
				{
					Name:        "archive",
					Description: "Archive a board.",
					Arguments: []commandArgument{
						argument("slug", "Board slug.").completedBy(completeDirectory("/boards")),
					},
					Handler: (*shell).archiveAdminBoard,
				},
			},
		},
		{
			Name:        "invite",
			Group:       "Administration",
			AdminOnly:   true,
			Description: "Manage member invitations.",
			Subcommands: []command{
				{
					Name:        "create",
					Description: "Create an invitation code.",
					Arguments: []commandArgument{
						optionalArgument("duration", "Validity period, such as 168h."),
					},
					Handler: (*shell).createAdminInvite,
				},
				{
					Name:        "list",
					Description: "List invitation codes and their status.",
					Handler:     func(sh *shell, ctx context.Context, _ []string) { sh.listAdminInvites(ctx) },
				},
				{
					Name:        "revoke",
					Description: "Revoke an unused invitation code.",
					Arguments: []commandArgument{
						argument("code", "Invitation code.").completedBy(completeActiveInviteCodes),
					},
					Handler: (*shell).revokeAdminInvite,
				},
			},
		},
		{
			Name:        "users",
			Group:       "Administration",
			AdminOnly:   true,
			Description: "List registered members.",
			Handler:     func(sh *shell, ctx context.Context, _ []string) { sh.listUsers(ctx) },
		},
		{
			Name:        "user",
			Group:       "Administration",
			AdminOnly:   true,
			Description: "Manage member account status.",
			Subcommands: []command{
				{
					Name:        "suspend",
					Description: "Suspend a member account.",
					Arguments: []commandArgument{
						argument("username", "Member to suspend.").completedBy(completeDirectory("/users")),
					},
					Handler: func(sh *shell, ctx context.Context, args []string) {
						sh.setAdminUserStatus(ctx, args, service.StatusSuspended)
					},
				},
				{
					Name:        "activate",
					Description: "Activate a suspended member account.",
					Arguments: []commandArgument{
						argument("username", "Member to activate.").completedBy(completeDirectory("/users")),
					},
					Handler: func(sh *shell, ctx context.Context, args []string) {
						sh.setAdminUserStatus(ctx, args, service.StatusActive)
					},
				},
			},
		},
		{
			Name:        "exit",
			Aliases:     []string{"quit"},
			Group:       "General",
			Description: "Leave the forum.",
			Handler: func(sh *shell, _ context.Context, _ []string) {
				sh.addOutput("Disconnecting.")
				sh.done = true
			},
		},
	}
}

func boardCommands() []command {
	return []command{
		{
			Name:        "new",
			Group:       "Board",
			Description: "Create a thread in the current board.",
			Handler:     func(sh *shell, ctx context.Context, _ []string) { sh.startNewThread(ctx) },
		},
	}
}

func threadCommands() []command {
	return []command{
		{
			Name:        "reply",
			Group:       "Thread",
			Description: "Reply to the current thread.",
			Handler:     func(sh *shell, ctx context.Context, _ []string) { sh.startReply(ctx) },
		},
		{
			Name:        "delete-thread",
			Group:       "Thread",
			Description: "Delete this thread, or another thread by its number.",
			Arguments: []commandArgument{
				optionalArgument("thread-id", "Thread to delete, or the current thread if omitted.").
					completedBy(completeRecentThreadIDs),
			},
			Handler: (*shell).deleteOwnThread,
		},
		{
			Name:        "delete-reply",
			Group:       "Thread",
			Description: "Delete one of your replies by its number.",
			Arguments:   []commandArgument{argument("reply-id", "Reply to delete.")},
			Handler:     (*shell).deleteOwnReply,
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

// refreshActor reloads the member's account, so a suspension, a role change or a
// new time zone takes effect on their next command or Tab.
func (sh *shell) refreshActor(ctx context.Context) error {
	user, err := sh.session.Me(ctx)
	if err != nil {
		return err
	}
	sh.user = user
	sh.fs.timezone = user.Location()
	return nil
}

// commandAllowed reports whether the member may use cmd. It does no I/O.
func (sh *shell) commandAllowed(cmd command) bool {
	return !cmd.AdminOnly || sh.user.IsAdmin()
}

// contextSpecificCommands returns the commands supplied by the current location.
func (sh *shell) contextSpecificCommands() []command {
	return sh.location.object.Commands()
}

func (sh *shell) contextCommands() []command {
	return mergeScopedCommands(commandRegistry(), sh.contextSpecificCommands())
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

func (sh *shell) availableCommands() []command {
	commands := sh.contextCommands()
	visible := make([]command, 0, len(commands))
	for _, candidate := range commands {
		if sh.commandAllowed(candidate) {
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

// lookupContextCommand searches every command in scope, including commands
// that the member may not run. For such a command, execute then reports
// permission denied instead of treating the name as a typo.
func (sh *shell) lookupContextCommand(name string) (command, bool) {
	return lookupCommand(sh.contextCommands(), name)
}

// lookupAvailableCommand resolves only over commands the member may run.
func (sh *shell) lookupAvailableCommand(name string) (command, bool) {
	return lookupCommand(sh.availableCommands(), name)
}

func commandNamesForContext(sh *shell) []string {
	var names []string
	for _, candidate := range sh.availableCommands() {
		names = append(names, candidate.Name)
		names = append(names, candidate.Aliases...)
	}
	return names
}

var (
	errTooFewArguments  = errors.New("not enough arguments")
	errTooManyArguments = errors.New("too many arguments")
)

// validateArgs checks the number of arguments. Optional arguments may be left
// out, and a variadic last argument accepts any number of values.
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
