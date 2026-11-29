package tui

import (
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestExecuteRejectsInvalidArgumentCountsBeforeCallingHandlers(t *testing.T) {
	member := &sessionModel{
		user:     service.User{Role: service.RoleMember},
		location: rootNode(),
	}

	member.execute("pwd unexpected")
	got := strings.Join(member.output, "\n")
	if !strings.Contains(got, "Error: too many arguments") ||
		!strings.Contains(got, "Usage: pwd") {
		t.Fatalf("pwd with an extra argument was not rejected by the dispatcher: %q", got)
	}

	member.output = nil
	member.execute("cd")
	got = strings.Join(member.output, "\n")
	if !strings.Contains(got, "Error: not enough arguments") ||
		!strings.Contains(got, "Usage: cd <path>") {
		t.Fatalf("cd with no argument was not rejected by the dispatcher: %q", got)
	}

	member.output = nil
	member.execute("cd /boards extra")
	got = strings.Join(member.output, "\n")
	if !strings.Contains(got, "Error: too many arguments") ||
		!strings.Contains(got, "Usage: cd <path>") {
		t.Fatalf("cd with extra arguments was not rejected by the dispatcher: %q", got)
	}

	admin := &sessionModel{
		user:     service.User{Role: service.RoleAdmin},
		location: rootNode(),
	}
	admin.execute("help board create extra")
	got = strings.Join(admin.output, "\n")
	if !strings.Contains(got, "Error: too many arguments") ||
		!strings.Contains(got, "Usage: help [command] [subcommand]") {
		t.Fatalf("help with too many arguments was not rejected by the dispatcher: %q", got)
	}
}

func TestVariadicCommandsRequireTheirFirstArgument(t *testing.T) {
	for _, cmd := range []command{
		roomCommands()[1], // say
		roomCommands()[4], // place-item
		roomCommands()[5], // describe
	} {
		if err := cmd.validateArgs(nil); err == nil {
			t.Errorf("%s accepted no arguments", cmd.Name)
		}
	}
	if err := roomCommands()[1].validateArgs([]string{"hello", "there"}); err != nil {
		t.Errorf("say rejected a multi-word message: %v", err)
	}
}

// TestCommandArgumentsAreWellFormed guards the assumptions argumentArity relies
// on now that Arguments is the only source of arity: a variadic argument must be
// last, and a required argument must not follow an optional one (the parser
// could not tell which positional value was omitted otherwise).
func TestCommandArgumentsAreWellFormed(t *testing.T) {
	commandSets := [][]command{
		commandRegistry(),
		boardCommands(),
		threadCommands(),
		worldCommands(),
		roomCommands(),
	}

	var check func(command)
	check = func(cmd command) {
		for _, child := range cmd.Subcommands {
			check(child)
		}
		var seenOptional, seenVariadic bool
		for _, arg := range cmd.Arguments {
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
