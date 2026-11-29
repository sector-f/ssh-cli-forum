package tui

import "fmt"

// commandArgsValidator validates the positional arguments passed to a command.
// Its shape mirrors Cobra's Args validators without depending on Cobra.
type commandArgsValidator func(command, []string) error

// NoArgs accepts only commands with no positional arguments.
func NoArgs() commandArgsValidator {
	return func(cmd command, args []string) error {
		if len(args) == 0 {
			return nil
		}
		return fmt.Errorf("%s accepts no arguments, received %d", cmd.Name, len(args))
	}
}

// ExactArgs requires exactly n positional arguments.
func ExactArgs(n int) commandArgsValidator {
	return func(cmd command, args []string) error {
		if len(args) == n {
			return nil
		}
		return fmt.Errorf("%s accepts exactly %d argument(s), received %d", cmd.Name, n, len(args))
	}
}

// MinimumNArgs requires at least n positional arguments.
func MinimumNArgs(n int) commandArgsValidator {
	return func(cmd command, args []string) error {
		if len(args) >= n {
			return nil
		}
		return fmt.Errorf("%s requires at least %d argument(s), received %d", cmd.Name, n, len(args))
	}
}

// MaximumNArgs accepts no more than n positional arguments.
func MaximumNArgs(n int) commandArgsValidator {
	return func(cmd command, args []string) error {
		if len(args) <= n {
			return nil
		}
		return fmt.Errorf("%s accepts at most %d argument(s), received %d", cmd.Name, n, len(args))
	}
}

// RangeArgs requires between min and max positional arguments, inclusive.
func RangeArgs(min, max int) commandArgsValidator {
	return func(cmd command, args []string) error {
		if len(args) >= min && len(args) <= max {
			return nil
		}
		return fmt.Errorf("%s accepts between %d and %d argument(s), received %d", cmd.Name, min, max, len(args))
	}
}

// ArbitraryArgs accepts any number of positional arguments.
func ArbitraryArgs() commandArgsValidator {
	return func(_ command, _ []string) error {
		return nil
	}
}
