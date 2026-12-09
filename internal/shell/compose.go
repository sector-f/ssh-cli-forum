package shell

import (
	"context"
	"strings"
)

// ask prompts until the member enters something that validate accepts. ok is
// false if they cancel with /cancel or Ctrl-C.
func (sh *shell) ask(prompt, required string, validate func(string) error) (answer string, ok bool) {
	for {
		line, err := sh.readText(prompt)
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

// readBody opens the editor and returns what the member writes. verb names what
// Ctrl-D does, and limit is the most characters that the editor accepts. ok is
// false if the member cancels or the connection ends.
func (sh *shell) readBody(ctx context.Context, verb string, limit int) (body string, ok bool) {
	return sh.editText(ctx, verb, limit)
}
