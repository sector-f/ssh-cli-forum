package shell

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// screen is a member's terminal that sends keys and records everything written
// to it.
type screen struct {
	keys    keystrokes
	written bytes.Buffer
}

func (s *screen) Read(p []byte) (int, error)  { return s.keys.Read(p) }
func (s *screen) Write(p []byte) (int, error) { return s.written.Write(p) }

// pipeTerminal returns a Terminal whose member types into the returned pipe,
// and the buffer that holds what the Terminal writes. A pipe's Write returns
// once the Terminal has read it.
func pipeTerminal(t *testing.T) (*Terminal, *io.PipeWriter, *syncBuffer) {
	t.Helper()
	session, member := io.Pipe()
	t.Cleanup(func() { member.Close() })
	written := &syncBuffer{}
	return NewTerminal(struct {
		io.Reader
		io.Writer
	}{session, written}), member, written
}

type textResult struct {
	text string
	ok   bool
}

// inBackground runs read in a goroutine, and returns a channel that receives
// its result.
func inBackground(read func() (string, bool)) <-chan textResult {
	result := make(chan textResult, 1)
	go func() {
		text, ok := read()
		result <- textResult{text, ok}
	}()
	return result
}

// await returns the result from inBackground, and fails the test if it takes
// more than 10 seconds.
func await(t *testing.T, result <-chan textResult) textResult {
	t.Helper()
	select {
	case r := <-result:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the member's text")
		return textResult{}
	}
}

func TestTheEditorReturnsWhatTheMemberTyped(t *testing.T) {
	m := newTestForum(t, "alice").model("alice")
	term, member, written := pipeTerminal(t)
	term.history.record("whoami")
	m.useTerminal(context.Background(), term)

	result := inBackground(func() (string, bool) { return m.readBody(context.Background(), "post", 100) })
	for _, keys := range []string{"héllo", "\r", "\tx", "\x1b[A", "\x04"} {
		typeKeys(t, member, keys)
	}

	if got, want := await(t, result), (textResult{"héllo\n    x", true}); got != want {
		t.Errorf("readBody() = %q, %v; want %q, true", got.text, got.ok, want.text)
	}
	if output := written.take(); strings.Contains(output, "whoami") {
		t.Errorf("the editor showed the command whoami:\n%q", output)
	}
}

func TestTheShellGetsTheKeyAfterTheEditor(t *testing.T) {
	term, member, _ := pipeTerminal(t)

	edited := inBackground(func() (string, bool) { return term.Edit(context.Background(), "post", 100) })
	typeKeys(t, member, "hi")
	typeKeys(t, member, "\x04")
	if got := await(t, edited); got != (textResult{"hi", true}) {
		t.Fatalf("Edit() = %q, %v; want \"hi\", true", got.text, got.ok)
	}

	line := inBackground(func() (string, bool) {
		line, err := term.ReadLine("> ")
		return line, err == nil
	})
	typeKeys(t, member, "whoami\r")
	if got := await(t, line); got != (textResult{"whoami", true}) {
		t.Errorf("ReadLine() = %q, %v; want \"whoami\", true", got.text, got.ok)
	}
}

func TestTheEditorClosesWhenTheSessionEnds(t *testing.T) {
	term, member, _ := pipeTerminal(t)

	edited := inBackground(func() (string, bool) { return term.Edit(context.Background(), "post", 100) })
	typeKeys(t, member, "half a post")
	member.Close()
	if got := await(t, edited); got != (textResult{}) {
		t.Errorf("Edit() = %q, %v; want \"\", false", got.text, got.ok)
	}
}

func TestNoticesWaitWhileTheEditorIsOpen(t *testing.T) {
	term, member, written := pipeTerminal(t)

	edited := inBackground(func() (string, bool) { return term.Edit(context.Background(), "post", 100) })
	typeKeys(t, member, "a")
	// The Terminal reads "b" only after the editor has taken "a", so the editor
	// is running once this returns.
	typeKeys(t, member, "b")
	if _, err := term.Write([]byte("notice\r\n")); err != nil {
		t.Fatal(err)
	}
	before := written.take()
	if strings.Contains(before, "notice") {
		t.Errorf("the notice appeared while the editor was open:\n%q", before)
	}

	typeKeys(t, member, "\x04")
	await(t, edited)
	output := before + written.take()
	closed := strings.LastIndex(output, "\x1b[?2004l")
	if closed < 0 || strings.LastIndex(output, "notice") < closed {
		t.Errorf("the notice did not appear after the editor closed:\n%q", output)
	}
}

// pasteStart and pasteEnd are what a terminal sends around pasted text.
const (
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

func TestAPastedLineAtThePromptDoesNotRun(t *testing.T) {
	m := newTestForum(t, "alice").model("alice")
	display := &screen{keys: keystrokes{pasteStart + "whoami\r" + pasteEnd, "exit\r"}}
	term := NewTerminal(display)
	m.useTerminal(context.Background(), term)
	m.serve(context.Background(), term.history.record)

	written := display.written.String()
	if !strings.Contains(written, "Pasted line not run: whoami") {
		t.Errorf("the shell did not say that it skipped the line:\n%q", written)
	}
	if strings.Contains(written, "alice (member)") {
		t.Errorf("the shell ran the pasted line:\n%q", written)
	}
}

func TestAPastedAnswerMustBeOneLine(t *testing.T) {
	m := newTestForum(t, "alice").model("alice")
	display := &screen{keys: keystrokes{pasteStart + "a\nb" + pasteEnd, "\r", "typed\r"}}
	m.useTerminal(context.Background(), NewTerminal(display))

	answer, ok := m.ask("Title: ", "A title is required.", func(string) error { return nil })
	if answer != "typed" || !ok {
		t.Errorf("ask() = %q, %v; want \"typed\", true", answer, ok)
	}
	if written := display.written.String(); !strings.Contains(written, "Enter a single line.") {
		t.Errorf("ask did not refuse two lines:\n%q", written)
	}
}

func TestTheEditorTurnsBracketedPasteBackOn(t *testing.T) {
	term, member, written := pipeTerminal(t)
	term.SetBracketedPaste(true)

	edited := inBackground(func() (string, bool) { return term.Edit(context.Background(), "post", 100) })
	typeKeys(t, member, "\x04")
	await(t, edited)
	if output := written.take(); !strings.HasSuffix(output, "\x1b[?2004h") {
		t.Errorf("the output does not end by turning bracketed paste on:\n%q", output)
	}
}

// A member can paste a title and more text at once. The editor then receives the
// end of the paste, and the prompt must not wait for it.
func TestAPasteThatEndsInTheEditorDoesNotAffectThePrompt(t *testing.T) {
	term, member, _ := pipeTerminal(t)

	title := inBackground(func() (string, bool) {
		line, err := term.ReadText("Title: ")
		return line, errors.Is(err, ErrPasted)
	})
	typeKeys(t, member, pasteStart+"My title\r")
	if got := await(t, title); got != (textResult{"My title", true}) {
		t.Fatalf("ReadText() = %q, pasted %v; want \"My title\", true", got.text, got.ok)
	}

	edited := inBackground(func() (string, bool) { return term.Edit(context.Background(), "post", 100) })
	typeKeys(t, member, "the rest"+pasteEnd)
	typeKeys(t, member, "\x04")
	await(t, edited)

	line := inBackground(func() (string, bool) {
		line, err := term.ReadLine("> ")
		return line, err == nil
	})
	typeKeys(t, member, "whoami\r")
	if got := await(t, line); got != (textResult{"whoami", true}) {
		t.Errorf("ReadLine() = %q, ran %v; want \"whoami\", true", got.text, got.ok)
	}
}
