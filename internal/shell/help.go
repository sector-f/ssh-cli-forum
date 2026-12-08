package shell

import (
	"fmt"
	"strings"
)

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
