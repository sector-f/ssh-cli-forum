package shell

import (
	"strings"
	"testing"
)

func TestExecuteRejectsInvalidArgumentCountsBeforeCallingHandlers(t *testing.T) {
	f := newTestForum(t, "alice")
	member := f.model("alice")

	got := run(member, "pwd unexpected")
	if !strings.Contains(got, "Error: too many arguments") ||
		!strings.Contains(got, "Usage: pwd") {
		t.Fatalf("pwd with an extra argument was not rejected by the dispatcher: %q", got)
	}

	got = run(member, "cd /boards extra")
	if !strings.Contains(got, "Error: too many arguments") ||
		!strings.Contains(got, "Usage: cd [path]") {
		t.Fatalf("cd with extra arguments was not rejected by the dispatcher: %q", got)
	}

	got = run(f.model("admin"), "help board create extra")
	if !strings.Contains(got, "Error: too many arguments") ||
		!strings.Contains(got, "Usage: help [command] [subcommand]") {
		t.Fatalf("help with too many arguments was not rejected by the dispatcher: %q", got)
	}
}

func TestVariadicCommandsRequireTheirFirstArgument(t *testing.T) {
	for _, name := range []string{"say", "emote", "place-item", "describe"} {
		cmd := roomCommand(t, name)
		if err := cmd.validateArgs(nil); err == nil {
			t.Errorf("%s accepted no arguments", cmd.Name)
		}
	}
	for _, name := range []string{"say", "emote"} {
		if err := roomCommand(t, name).validateArgs([]string{"hello", "there"}); err != nil {
			t.Errorf("%s rejected a multi-word argument: %v", name, err)
		}
	}
}

// roomCommand returns the room command with the given name.
func roomCommand(t *testing.T, name string) command {
	t.Helper()
	cmd, ok := lookupCommand(roomCommands(), name)
	if !ok {
		t.Fatalf("there is no room command %q", name)
	}
	return cmd
}

// TestCommandArgumentsAreWellFormed checks the ordering rules that validateArgs
// and commandArgumentAt rely on. A variadic argument must be last, as must an
// argument that takes the rest of the line. A required argument must not follow
// an optional one, because otherwise the parser could not tell which positional
// value the member omitted.
func TestCommandArgumentsAreWellFormed(t *testing.T) {
	commandSets := [][]command{
		commandRegistry(),
		boardCommands(),
		threadCommands(),
		roomCommands(),
	}

	var check func(command)
	check = func(cmd command) {
		for _, child := range cmd.Subcommands {
			check(child)
		}
		var seenOptional, seenVariadic bool
		for i, arg := range cmd.Arguments {
			if arg.Rest && i != len(cmd.Arguments)-1 {
				t.Errorf("command %q has an argument after %q, which takes the rest of the line", cmd.Name, arg.Name)
			}
			if seenVariadic {
				t.Errorf("command %q has an argument after a variadic one", cmd.Name)
			}
			if !arg.Optional && seenOptional {
				t.Errorf("command %q has a required argument %q after an optional one", cmd.Name, arg.Name)
			}
			if arg.Optional {
				seenOptional = true
			}
			if arg.Variadic {
				seenVariadic = true
			}
		}
	}

	for _, commands := range commandSets {
		for _, cmd := range commands {
			check(cmd)
		}
	}
}
