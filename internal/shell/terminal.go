package shell

import (
	"bytes"
	"errors"
	"io"

	"golang.org/x/term"
)

// ErrInterrupted is the error that Terminal.ReadLine returns when the member
// presses Ctrl-C.
var ErrInterrupted = errors.New("interrupted")

// interruptKey is the key that interruptInput sends in place of Ctrl-C. U+E003
// is in Unicode's private use area, so no keyboard sends it.
const interruptKey = ''

// Terminal is the line editor that a member types into. It wraps a
// term.Terminal, and gives it a History that holds only the commands the shell
// records.
//
// term.Terminal returns io.EOF for Ctrl-C, but it keeps the Ctrl-C in its input
// buffer, so every later ReadLine returns io.EOF too. Terminal never lets
// term.Terminal see a Ctrl-C. interruptInput sends interruptKey and Enter in
// its place, and handleKey turns interruptKey into ErrInterrupted.
type Terminal struct {
	t       *term.Terminal
	history *History
	// complete handles every key except interruptKey. Run sets it to the
	// shell's tab completion. It is nil during signup.
	complete func(line string, pos int, key rune) (newLine string, newPos int, ok bool)
	// interrupted records that the member pressed Ctrl-C on the line that
	// ReadLine is reading.
	interrupted bool
}

// NewTerminal returns a Terminal that reads keys from rw and writes to rw.
func NewTerminal(rw io.ReadWriter) *Terminal {
	t := &Terminal{history: NewHistory()}
	input := &interruptInput{r: rw}
	t.t = term.NewTerminal(struct {
		io.Reader
		io.Writer
	}{input, rw}, "")
	t.t.History = t.history
	t.t.AutoCompleteCallback = t.handleKey
	return t
}

// ReadLine shows prompt and returns the line that the member types. It returns
// ErrInterrupted if the member presses Ctrl-C, and io.EOF if they press Ctrl-D
// on an empty line.
func (t *Terminal) ReadLine(prompt string) (string, error) {
	t.t.SetPrompt(prompt)
	line, err := t.t.ReadLine()
	if t.interrupted {
		t.interrupted = false
		return "", ErrInterrupted
	}
	return line, err
}

// Write prints p above the prompt. It is safe to call while another goroutine
// is in ReadLine.
func (t *Terminal) Write(p []byte) (int, error) {
	return t.t.Write(p)
}

// SetSize tells the terminal the width and height of the member's window.
func (t *Terminal) SetSize(width, height int) error {
	return t.t.SetSize(width, height)
}

// handleKey is the term.Terminal's AutoCompleteCallback, which term.Terminal
// calls for every key it does not handle itself. For interruptKey, handleKey
// marks the line as interrupted and shows "^C" at its end. The Enter that
// follows interruptKey then makes ReadLine return. handleKey passes every other
// key to complete.
func (t *Terminal) handleKey(line string, pos int, key rune) (newLine string, newPos int, ok bool) {
	if key == interruptKey {
		t.interrupted = true
		shown := line + "^C"
		return shown, len(shown), true
	}
	if t.complete == nil {
		return "", 0, false
	}
	return t.complete(line, pos, key)
}

// interruptInput reads from r, and replaces each Ctrl-C with interruptKey
// followed by Enter.
type interruptInput struct {
	r io.Reader
	// pending holds input that Read has not returned yet.
	pending []byte
	// err is the error from r, which Read returns once pending is empty.
	err error
}

var (
	ctrlC       = []byte{3}
	interrupted = []byte(string(interruptKey) + "\r")
)

func (in *interruptInput) Read(p []byte) (int, error) {
	for len(in.pending) == 0 {
		if in.err != nil {
			return 0, in.err
		}
		buf := make([]byte, max(len(p), 1))
		n, err := in.r.Read(buf)
		in.pending = bytes.ReplaceAll(buf[:n], ctrlC, interrupted)
		in.err = err
	}
	n := copy(p, in.pending)
	in.pending = in.pending[n:]
	return n, nil
}
