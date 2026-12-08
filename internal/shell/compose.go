package shell

import (
	"strings"
)

// ask prompts until the member enters something that validate accepts. ok is
// false if they cancel with /cancel or Ctrl-C.
func (sh *shell) ask(prompt, required string, validate func(string) error) (answer string, ok bool) {
	for {
		line, err := sh.readLine(prompt)
		line = strings.TrimSpace(line)
		if err != nil || line == "/cancel" {
			return "", false
		}
		if line == "" {
			sh.addOutput(required)
			continue
		}
		if err := validate(line); err != nil {
			sh.fail(err)
			continue
		}
		return line, true
	}
}

// readBody reads lines until the member enters a line that contains only ".".
// It stores a line that contains only ".." as a literal ".". ok is false if the
// member entered /cancel or pressed Ctrl-C.
func (sh *shell) readBody() (body string, ok bool) {
	var lines []string
	for {
		line, err := sh.readLine("| ")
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

// composeHint tells the member how to finish writing. noun is "post" or
// "message".
func composeHint(noun string) string {
	return "Write your " + noun + ". End it with a line that contains only '.', or type /cancel to give up."
}
