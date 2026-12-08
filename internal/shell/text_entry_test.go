package shell

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// screen is a member's terminal that sends keys and records everything written
// to it.
type screen struct {
	keys    keystrokes
	written bytes.Buffer
}

func (s *screen) Read(p []byte) (int, error)  { return s.keys.Read(p) }
func (s *screen) Write(p []byte) (int, error) { return s.written.Write(p) }

func TestTabAndUpInAPostStayInThePost(t *testing.T) {
	m := newTestForum(t, "alice").model("alice")
	display := &screen{keys: keystrokes{"\tx\r", "\x1b[A\r", ".\r"}}
	term := NewTerminal(display)
	term.history.record("whoami")
	m.useTerminal(context.Background(), term)

	body, ok := m.readBody()
	if want := "    x\n"; !ok || body != want {
		t.Errorf("readBody() = %q, %v; want %q, true", body, ok, want)
	}
	if written := display.written.String(); strings.Contains(written, "whoami") {
		t.Errorf("the editor showed the command whoami:\n%q", written)
	}
}
