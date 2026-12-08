package shell

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

	"golang.org/x/term"
)

// ErrInterrupted is the error that Terminal.ReadLine returns when the member
// presses Ctrl-C.
var ErrInterrupted = errors.New("interrupted")

// interruptKey and endKey are the keys that keyInput sends in place of Ctrl-C
// and Ctrl-D. They are in Unicode's private use area, so no keyboard sends
// them.
const (
	interruptKey = ''
	endKey       = ''
)

// tabSpaces is what the shell writes in place of a tab.
const tabSpaces = "    "

// Terminal is the line editor that a member types into. It wraps a
// term.Terminal, and gives it a History that holds only the commands the shell
// records.
//
// term.Terminal returns io.EOF for Ctrl-C, and for Ctrl-D on an empty line, but
// it keeps that key in its input buffer, so every later ReadLine returns io.EOF
// too. Terminal never lets term.Terminal see either key. keyInput sends
// interruptKey and endKey in their place, and handleKey ends the line itself.
type Terminal struct {
	t       *term.Terminal
	input   *keyInput
	history *History
	// complete handles every key except interruptKey and endKey, unless ReadText
	// is reading. Run sets it to the shell's tab completion. It is nil during
	// signup.
	complete func(line string, pos int, key rune) (newLine string, newPos int, ok bool)
	// text is true while ReadText reads.
	text bool
	// endErr is the error that ReadLine returns for the line it is reading.
	// handleKey sets it when the member presses Ctrl-C, or Ctrl-D on an empty
	// line.
	endErr error
}

// NewTerminal returns a Terminal that reads keys from rw and writes to rw.
func NewTerminal(rw io.ReadWriter) *Terminal {
	t := &Terminal{input: &keyInput{r: rw}, history: NewHistory()}
	t.t = term.NewTerminal(struct {
		io.Reader
		io.Writer
	}{t.input, rw}, "")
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
	if t.endErr != nil {
		err, t.endErr = t.endErr, nil
		return "", err
	}
	return line, err
}

// ReadText shows prompt and returns a line of text that belongs to a title or
// a post. While it reads, Tab inserts four spaces, and the up and down arrows
// don't bring back commands.
func (t *Terminal) ReadText(prompt string) (string, error) {
	t.text, t.history.hidden = true, true
	defer func() { t.text, t.history.hidden = false, false }()
	return t.ReadLine(prompt)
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
// calls for every key it does not handle itself. pos and newPos are byte
// offsets into the line.
//
// For interruptKey, handleKey shows "^C" at the end of the line and ends the
// line with ErrInterrupted. For endKey on an empty line, it ends the line with
// io.EOF. For endKey on a line with text, it deletes the character under the
// cursor, as term.Terminal does for Ctrl-D.
//
// While ReadText reads, handleKey inserts four spaces for Tab and leaves every
// other key to term.Terminal. Otherwise, it passes every other key to complete.
func (t *Terminal) handleKey(line string, pos int, key rune) (newLine string, newPos int, ok bool) {
	switch {
	case key == interruptKey:
		t.endLine(ErrInterrupted)
		shown := line + "^C"
		return shown, len(shown), true
	case key == endKey && line == "":
		t.endLine(io.EOF)
		return "", 0, true
	case key == endKey:
		_, size := utf8.DecodeRuneInString(line[pos:])
		return line[:pos] + line[pos+size:], pos, true
	case t.text && key == '\t':
		return line[:pos] + tabSpaces + line[pos:], pos + len(tabSpaces), true
	case t.text || t.complete == nil:
		return "", 0, false
	default:
		return t.complete(line, pos, key)
	}
}

// endLine makes ReadLine return err once term.Terminal has finished the line.
// It does that by pressing Enter for the member.
func (t *Terminal) endLine(err error) {
	t.endErr = err
	t.input.pressEnter()
}

// keyInput reads keys from r, and replaces each Ctrl-C with interruptKey and
// each Ctrl-D with endKey. Each Read ends after the first replaced key, so that
// an Enter from pressEnter comes straight after that key.
type keyInput struct {
	r io.Reader
	// pending holds input that Read has not returned yet.
	pending []byte
	// err is the error from r, which Read returns once pending is empty.
	err error
}

var controlKeys = strings.NewReplacer("\x03", string(interruptKey), "\x04", string(endKey))

func (in *keyInput) Read(p []byte) (int, error) {
	for len(in.pending) == 0 {
		if in.err != nil {
			return 0, in.err
		}
		buf := make([]byte, max(len(p), 1))
		n, err := in.r.Read(buf)
		in.pending = []byte(controlKeys.Replace(string(buf[:n])))
		in.err = err
	}
	end := len(in.pending)
	if i := bytes.IndexAny(in.pending, string([]rune{interruptKey, endKey})); i >= 0 {
		_, size := utf8.DecodeRune(in.pending[i:])
		end = i + size
	}
	n := copy(p, in.pending[:end])
	in.pending = in.pending[n:]
	return n, nil
}

// pressEnter makes the next Read return Enter, ahead of any other pending
// input.
func (in *keyInput) pressEnter() {
	in.pending = append([]byte{'\r'}, in.pending...)
}
