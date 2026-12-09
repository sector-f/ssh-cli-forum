package shell

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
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
	written := &syncBuffer{}
	term, member := terminalWritingTo(t, written)
	return term, member, written
}

// terminalWritingTo returns a Terminal that writes to w, and the pipe that its
// member types into.
func terminalWritingTo(t *testing.T, w io.Writer) (*Terminal, *io.PipeWriter) {
	t.Helper()
	session, member := io.Pipe()
	t.Cleanup(func() { member.Close() })
	return NewTerminal(struct {
		io.Reader
		io.Writer
	}{session, w}), member
}

// watchedBuffer holds what a Terminal writes, and lets a test wait until some
// text appears.
type watchedBuffer struct {
	mu   sync.Mutex
	text strings.Builder
	// changed has room for one value. Write sends on it without blocking.
	changed chan struct{}
}

func (w *watchedBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	select {
	case w.changed <- struct{}{}:
	default:
	}
	return w.text.Write(p)
}

// String returns everything written so far.
func (w *watchedBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.text.String()
}

// waitFor waits until text appears in the output, and fails the test if it
// takes more than 10 seconds.
func (w *watchedBuffer) waitFor(t *testing.T, text string) {
	t.Helper()
	w.waitUntil(t, func(output string) bool { return strings.Contains(output, text) })
}

// waitUntil waits until done accepts the output, and fails the test if it takes
// more than 10 seconds.
func (w *watchedBuffer) waitUntil(t *testing.T, done func(output string) bool) {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for !done(w.String()) {
		select {
		case <-w.changed:
		case <-timeout:
			t.Fatalf("timed out waiting for the output:\n%q", w.String())
		}
	}
}

// watchedTerminal is like pipeTerminal, but its buffer lets a test wait for
// output.
func watchedTerminal(t *testing.T) (*Terminal, *io.PipeWriter, *watchedBuffer) {
	t.Helper()
	written := &watchedBuffer{changed: make(chan struct{}, 1)}
	term, member := terminalWritingTo(t, written)
	return term, member, written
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

// clearsScreen is what the Terminal writes to clear the member's screen.
const clearsScreen = "\x1b[H\x1b[2J"

// waitForEditor returns once the editor is running and has handled every key
// typed before the call. It types three right arrows, which move nothing when
// the cursor is at the end of the draft. Bubble Tea can read two chunks ahead
// of the keys that it is still delivering, so two arrows are not enough.
func waitForEditor(t *testing.T, member io.Writer) {
	t.Helper()
	for range 3 {
		typeKeys(t, member, "\x1b[C")
	}
}

func TestTheEditorStartsAgainWhenTheWidthChanges(t *testing.T) {
	term, member, written := watchedTerminal(t)

	edited := inBackground(func() (string, bool) { return term.Edit(context.Background(), "post", 100) })
	typeKeys(t, member, "abc")
	waitForEditor(t, member)
	check(t, term.SetSize(40, 24))
	// The first program has stopped reading once the screen is clear.
	written.waitFor(t, clearsScreen)
	typeKeys(t, member, "d")
	typeKeys(t, member, "\x04")

	if got := await(t, edited); got != (textResult{"abcd", true}) {
		t.Errorf("Edit() = %q, %v; want \"abcd\", true", got.text, got.ok)
	}
}

func TestTheEditorKeepsRunningWhenOnlyTheHeightChanges(t *testing.T) {
	term, member, written := watchedTerminal(t)

	edited := inBackground(func() (string, bool) { return term.Edit(context.Background(), "post", 100) })
	typeKeys(t, member, "abc")
	waitForEditor(t, member)
	check(t, term.SetSize(80, 30))
	typeKeys(t, member, "d")
	typeKeys(t, member, "\x04")

	if got := await(t, edited); got != (textResult{"abcd", true}) {
		t.Errorf("Edit() = %q, %v; want \"abcd\", true", got.text, got.ok)
	}
	if output := written.String(); strings.Contains(output, "\x1b[2J") {
		t.Errorf("the editor cleared the screen:\n%q", output)
	}
}

func TestTheEditorShowsTheConversationAgainAfterARestart(t *testing.T) {
	term, member, written := watchedTerminal(t)
	_, err := term.Write([]byte("first context\r\nsecond context\r\n"))
	check(t, err)
	typeKeys(t, member, "Hi\r")
	_, err = term.ReadLine("Thread title: ")
	check(t, err)

	edited := inBackground(func() (string, bool) { return term.Edit(context.Background(), "post", 100) })
	// The renderer leaves out the space after "|" on an empty row, so the test
	// writes a draft.
	typeKeys(t, member, "draft")
	waitForEditor(t, member)
	check(t, term.SetSize(40, 24))
	afterClear := func(output string) string {
		return output[max(0, strings.LastIndex(output, clearsScreen)):]
	}
	written.waitUntil(t, func(output string) bool {
		return strings.Contains(output, clearsScreen) && strings.Contains(afterClear(output), "| draft")
	})
	typeKeys(t, member, "\x04")
	await(t, edited)

	redrawn := afterClear(written.String())
	replied := strings.Index(redrawn, "second context")
	title := strings.Index(redrawn, "Thread title: Hi")
	draft := strings.Index(redrawn, "| ")
	if replied < 0 || title < replied || draft < title {
		t.Errorf("the screen after the restart is out of order:\n%q", redrawn)
	}
}

func TestTheTranscriptLeavesOutPastedControlKeys(t *testing.T) {
	term, member, _ := pipeTerminal(t)

	line := inBackground(func() (string, bool) {
		line, err := term.ReadLine("> ")
		return line, errors.Is(err, ErrPasted)
	})
	typeKeys(t, member, pasteStart+"a\x03b\r"+pasteEnd)
	if got := await(t, line); got != (textResult{"ab", true}) {
		t.Fatalf("ReadLine() = %q, pasted %v; want \"ab\", true", got.text, got.ok)
	}
	term.mu.Lock()
	defer term.mu.Unlock()
	if got, want := term.transcript.last(80, 10), []string{"> ab"}; !slices.Equal(got, want) {
		t.Errorf("transcript.last(80, 10) = %q, want %q", got, want)
	}
}
