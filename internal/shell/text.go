package shell

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// truncate shortens s to at most max characters. If it has to cut s, it ends the
// result with "...". It counts runes, so it never splits a multi-byte character.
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
// group words, and inside quotes a backslash escapes the next character. If
// limit is greater than zero and the line holds more than limit arguments,
// splitCommand parses only the first limit arguments and returns the rest of
// the line, trimmed and unparsed, as one more argument.
func splitCommand(line string, limit int) ([]string, error) {
	var args []string
	var current strings.Builder
	var quote rune
	started, escaped := false, false // started is true while an argument is open, even if it is empty
	for i, r := range line {
		if limit > 0 && len(args) == limit && !unicode.IsSpace(r) {
			return append(args, strings.TrimSpace(line[i:])), nil
		}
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

// joinList joins items as "a", "a and b", or "a, b, and c".
func joinList(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	case 2:
		return items[0] + " and " + items[1]
	}
	return strings.Join(items[:len(items)-1], ", ") + ", and " + items[len(items)-1]
}
