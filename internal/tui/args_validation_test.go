package tui

import (
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestCommandArgumentValidators(t *testing.T) {
	tests := []struct {
		name      string
		validator commandArgsValidator
		valid     func(int) bool
	}{
		{name: "no args", validator: NoArgs(), valid: func(n int) bool { return n == 0 }},
		{name: "exact", validator: ExactArgs(2), valid: func(n int) bool { return n == 2 }},
		{name: "minimum", validator: MinimumNArgs(2), valid: func(n int) bool { return n >= 2 }},
		{name: "maximum", validator: MaximumNArgs(2), valid: func(n int) bool { return n <= 2 }},
		{name: "range", validator: RangeArgs(1, 3), valid: func(n int) bool { return n >= 1 && n <= 3 }},
		{name: "arbitrary", validator: ArbitraryArgs(), valid: func(int) bool { return true }},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cmd := command{Name: "test"}
			for count := 0; count <= 5; count++ {
				err := test.validator(cmd, make([]string, count))
				if got, want := err == nil, test.valid(count); got != want {
					t.Errorf("validator with %d argument(s): valid = %t, want %t (error: %v)", count, got, want, err)
				}
			}
		})
	}
}

func TestCommandValidatorsMatchArgumentMetadata(t *testing.T) {
	commandSets := [][]command{
		commandRegistry(),
		boardCommands(),
		threadCommands(),
		worldCommands(),
		roomCommands(),
	}

	var check func(command)
	check = func(cmd command) {
		if len(cmd.Subcommands) > 0 {
			for _, child := range cmd.Subcommands {
				check(child)
			}
			return
		}
		if cmd.Args == nil {
			t.Errorf("command %q has no argument validator", cmd.Name)
			return
		}

		minimum, maximum := argumentCountBounds(cmd.Arguments)
		limit := 8
		if maximum >= 0 && maximum+2 > limit {
			limit = maximum + 2
		}
		for count := 0; count <= limit; count++ {
			err := cmd.Args(cmd, make([]string, count))
			wantValid := count >= minimum && (maximum < 0 || count <= maximum)
			if gotValid := err == nil; gotValid != wantValid {
				t.Errorf(
					"command %q validator accepts %d argument(s) = %t; metadata allows %d..%d",
					cmd.Name, count, gotValid, minimum, maximum,
				)
			}
		}
	}

	for _, commands := range commandSets {
		for _, cmd := range commands {
			check(cmd)
		}
	}
}

// argumentCountBounds converts the help/completion metadata into the
// positional argument range it describes. A negative maximum means variadic.
func argumentCountBounds(arguments []commandArgument) (minimum, maximum int) {
	for _, argument := range arguments {
		if !argument.Optional {
			minimum++
		}
		if argument.Variadic {
			return minimum, -1
		}
		maximum++
	}
	return minimum, maximum
}

func TestExecuteRejectsInvalidArgumentCountsBeforeCallingHandlers(t *testing.T) {
	member := &sessionModel{
		user:     service.User{Role: service.RoleMember},
		location: rootNode(),
	}

	member.execute("pwd unexpected")
	got := strings.Join(member.output, "\n")
	if !strings.Contains(got, "Error: pwd accepts no arguments, received 1") ||
		!strings.Contains(got, "Usage: pwd") {
		t.Fatalf("pwd with an extra argument was not rejected by the dispatcher: %q", got)
	}

	member.output = nil
	member.execute("cd /boards extra")
	got = strings.Join(member.output, "\n")
	if !strings.Contains(got, "Error: cd accepts exactly 1 argument(s), received 2") ||
		!strings.Contains(got, "Usage: cd <path>") {
		t.Fatalf("cd with extra arguments was not rejected by the dispatcher: %q", got)
	}

	admin := &sessionModel{
		user:     service.User{Role: service.RoleAdmin},
		location: rootNode(),
	}
	admin.execute("help board create extra")
	got = strings.Join(admin.output, "\n")
	if !strings.Contains(got, "Error: help accepts between 0 and 2 argument(s), received 3") ||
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
		if err := cmd.Args(cmd, nil); err == nil {
			t.Errorf("%s accepted no arguments", cmd.Name)
		}
	}
	if err := roomCommands()[1].Args(roomCommands()[1], []string{"hello", "there"}); err != nil {
		t.Errorf("say rejected a multi-word message: %v", err)
	}
}
