package shell

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"golang.org/x/term"
)

// ErrInterrupted is the error that Terminal.ReadLine returns when the member
// presses Ctrl-C.
var ErrInterrupted = errors.New("interrupted")

// ErrPasted is the error that Terminal.ReadLine and Terminal.ReadText return
// with a line that came from a paste.
var ErrPasted = errors.New("pasted")

// interruptKey and endKey are the keys that keyInput sends in place of Ctrl-C
// and Ctrl-D. They are in Unicode's private use area, so no keyboard sends
// them.
const (
	interruptKey = ''
	endKey       = ''
)

// removeControlRunes removes interruptKey and endKey from a line. Only a paste
// can put them there, because handleKey doesn't see pasted keys.
var removeControlRunes = strings.NewReplacer(string(interruptKey), "", string(endKey), "")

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
	keys    *sessionInput
	input   *keyInput
	history *History
	// out is the writer that the Terminal was created with. Edit gives it to
	// Bubble Tea.
	out io.Writer
	// env is the environment that Edit gives Bubble Tea.
	env []string
	// mu guards width, height, program, held, bracketedPaste and transcript.
	mu sync.Mutex
	// width and height are the size of the member's window.
	width, height int
	// program is the newest program that Edit has started, or nil if the editor
	// is closed. While the editor is open, Bubble Tea owns the screen, so Write
	// must not write through term.Terminal.
	program *tea.Program
	// held is what Write received while the editor was open.
	held []byte
	// bracketedPaste is the last value given to SetBracketedPaste.
	bracketedPaste bool
	// transcript holds the newest lines that the screen has shown, apart from
	// the editor's own rows.
	transcript transcript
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
	keys := newSessionInput(rw)
	t := &Terminal{
		keys:    keys,
		input:   &keyInput{r: keys},
		history: NewHistory(),
		out:     rw,
		// term.Terminal starts with the same size.
		width:  80,
		height: 24,
	}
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
// on an empty line. It returns ErrPasted together with the line if the line came
// from a paste.
func (t *Terminal) ReadLine(prompt string) (string, error) {
	t.t.SetPrompt(prompt)
	line, err := t.t.ReadLine()
	// If term.Terminal returns a line, the screen shows the prompt and that
	// line.
	if err == nil || errors.Is(err, term.ErrPasteIndicator) {
		t.mu.Lock()
		t.transcript.add(prompt + removeControlRunes.Replace(line) + "\n")
		t.mu.Unlock()
	}
	if t.endErr != nil {
		err, t.endErr = t.endErr, nil
		return "", err
	}
	line = removeControlRunes.Replace(line)
	// Some terminals send pasted line breaks as "\n", which term.Terminal keeps
	// inside the line.
	if errors.Is(err, term.ErrPasteIndicator) || (err == nil && strings.Contains(line, "\n")) {
		return line, ErrPasted
	}
	return line, err
}

// ReadText shows prompt and returns a line of text that belongs to a title or
// a subject. While it reads, Tab inserts four spaces, and the up and down arrows
// don't bring back commands.
func (t *Terminal) ReadText(prompt string) (string, error) {
	t.text, t.history.hidden = true, true
	defer func() { t.text, t.history.hidden = false, false }()
	return t.ReadLine(prompt)
}

// Edit opens the editor below the prompt and returns the text that the member
// sends. ok is false if they cancel or the connection ends. verb names what
// Ctrl-D does, and limit is the most characters that the editor accepts. Call
// it only between two ReadLine calls.
func (t *Terminal) Edit(ctx context.Context, verb string, limit int) (text string, ok bool) {
	// Bubble Tea keeps running after its input ends, so Edit stops it when the
	// session's input ends.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-t.keys.ended:
			cancel()
		case <-ctx.Done():
		}
	}()

	t.mu.Lock()
	e := newEditor(verb, limit, t.width, t.height)
	t.mu.Unlock()
	var err error
	for {
		e, err = t.runEditor(ctx, e)
		if err != nil || e.result != restarting {
			break
		}
		e.result = editing
		t.redrawAbove()
	}
	t.closeEditor()
	// A paste that began at a title prompt can end inside the editor, and
	// term.Terminal would then wait for that end forever.
	t.input.endPaste()
	if err != nil || e.result != sent {
		return "", false
	}
	return e.text.Value(), true
}

// runEditor runs e until the member sends or cancels the draft, or until the
// editor stops to start again. It returns the final model.
func (t *Terminal) runEditor(ctx context.Context, e editor) (editor, error) {
	input := t.keys.borrow()
	defer input.Close()
	// runEditor holds mu while it creates the program, so that SetSize can't
	// change the size without telling the program.
	t.mu.Lock()
	program := tea.NewProgram(e,
		tea.WithInput(input),
		tea.WithOutput(t.out),
		tea.WithWindowSize(t.width, t.height),
		tea.WithEnvironment(t.env),
		// Bubble Tea would strip every style, because it doesn't see a TTY in an
		// SSH channel. This profile keeps the reverse video that shows a
		// selection, and drops colors.
		tea.WithColorProfile(colorprofile.ASCII),
		tea.WithContext(ctx),
		// Bubble Tea's signal handler would listen for the server process's
		// SIGINT and SIGTERM.
		tea.WithoutSignalHandler(),
	)
	t.program = program
	t.mu.Unlock()

	model, err := program.Run()
	if err != nil {
		return e, err
	}
	return model.(editor), nil
}

// redrawAbove clears the member's screen and prints again the newest lines
// that it showed, leaving room below them for the editor at its tallest. When
// the window's width changes, the terminal rewraps the editor's rows, and
// nothing tells Edit or Bubble Tea where they went, so only clearing the whole
// screen removes them.
func (t *Terminal) redrawAbove() {
	t.mu.Lock()
	defer t.mu.Unlock()
	var screen strings.Builder
	screen.WriteString("\x1b[H\x1b[2J") // Move to the top and clear the screen.
	for _, line := range t.transcript.last(t.width, t.height-editorHeight(t.height)-1) {
		screen.WriteString(line + "\r\n")
	}
	// If the write fails, the connection has ended, and ReadLine reports that.
	_, _ = io.WriteString(t.out, screen.String())
}

// closeEditor restores bracketed paste and writes what Write held while the
// editor was open. It holds mu until it has written, so that nothing newer can
// print first.
func (t *Terminal) closeEditor() {
	t.mu.Lock()
	defer t.mu.Unlock()
	// Bubble Tea turns bracketed paste off as it closes.
	if t.bracketedPaste {
		t.t.SetBracketedPasteMode(true)
	}
	t.transcript.add(string(t.held))
	// If the write fails, the connection has ended, and ReadLine reports that.
	_, _ = t.t.Write(t.held)
	t.program, t.held = nil, nil
}

// SetBracketedPaste asks the member's terminal to mark pasted text, or to stop
// marking it.
func (t *Terminal) SetBracketedPaste(on bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.bracketedPaste = on
	t.t.SetBracketedPasteMode(on)
}

// SetEnvironment sets the environment that Edit gives Bubble Tea, which reads
// TERM and other variables from it to decide what the member's terminal can do.
func (t *Terminal) SetEnvironment(env []string) {
	t.env = env
}

// Write prints p above the prompt. It is safe to call while another goroutine
// is in ReadLine or Edit. While the editor is open, Write holds p, and Edit
// prints it after the editor closes.
func (t *Terminal) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.program != nil {
		t.held = append(t.held, p...)
		return len(p), nil
	}
	t.transcript.add(string(p))
	return t.t.Write(p)
}

// Close stops the goroutine that reads the member's keys, if it is waiting for
// someone to take them. Call it once.
func (t *Terminal) Close() {
	close(t.keys.stop)
}

// SetSize tells the terminal the width and height of the member's window. If
// the editor is open and the width changes, the editor starts again.
func (t *Terminal) SetSize(width, height int) error {
	t.mu.Lock()
	var msg tea.Msg = tea.WindowSizeMsg{Width: width, Height: height}
	if width != t.width {
		msg = restartEditor{}
	}
	t.width, t.height = width, height
	program := t.program
	t.mu.Unlock()
	if program != nil {
		// Send returns at once if the program has ended.
		program.Send(msg)
	}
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

// sessionInput is the only reader of the member's keys. Its goroutine reads
// them and hands each chunk to whoever reads next, so a reader that stops
// early never loses keys.
type sessionInput struct {
	chunks chan []byte
	stop   chan struct{}
	// ended is closed when the goroutine has finished reading the session.
	ended chan struct{}
	// err is the error from the session, or io.EOF if stop was closed. The
	// goroutine sets it before it closes chunks.
	err error
	// pending holds the part of a chunk that the last reader didn't take.
	pending []byte
}

// newSessionInput starts the goroutine that reads r.
func newSessionInput(r io.Reader) *sessionInput {
	in := &sessionInput{chunks: make(chan []byte), stop: make(chan struct{}), ended: make(chan struct{})}
	go in.receive(r)
	return in
}

// receive sends each chunk that it reads from r on chunks. It closes chunks and
// returns when r returns an error, or when stop is closed while it waits to
// send a chunk.
func (in *sessionInput) receive(r io.Reader) {
	defer close(in.ended)
	defer close(in.chunks)
	for {
		buf := make([]byte, 1024)
		n, err := r.Read(buf)
		if n > 0 {
			select {
			case in.chunks <- buf[:n]:
			case <-in.stop:
				in.err = io.EOF
				return
			}
		}
		if err != nil {
			in.err = err
			return
		}
	}
}

// Read returns the member's next keys. It blocks until keys arrive.
func (in *sessionInput) Read(p []byte) (int, error) {
	return in.read(p, nil)
}

// read is like Read, but it returns io.EOF once closed is closed. It keeps any
// keys that arrive at that moment in pending.
func (in *sessionInput) read(p []byte, closed <-chan struct{}) (int, error) {
	if len(in.pending) == 0 {
		select {
		case chunk, ok := <-in.chunks:
			if !ok {
				return 0, in.err
			}
			in.pending = chunk
		case <-closed:
		}
	}
	select {
	case <-closed:
		return 0, io.EOF
	default:
	}
	n := copy(p, in.pending)
	in.pending = in.pending[n:]
	return n, nil
}

// borrow returns a reader of the member's keys that can stop waiting. After
// Close, its Read returns io.EOF at once, and keys that it didn't read stay
// for the next reader. Only one reader may read at a time.
func (in *sessionInput) borrow() *borrowedInput {
	return &borrowedInput{in: in, closed: make(chan struct{})}
}

// borrowedInput is the reader that sessionInput.borrow returns.
type borrowedInput struct {
	in     *sessionInput
	closed chan struct{}
	// mu is held during each Read, so that Close can wait for a Read that is in
	// progress.
	mu sync.Mutex
}

func (b *borrowedInput) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.in.read(p, b.closed)
}

// Close ends a Read that is waiting for keys, and returns once no Read is in
// progress, so that the next reader can start. Call it once.
func (b *borrowedInput) Close() {
	close(b.closed)
	b.mu.Lock()
	defer b.mu.Unlock()
}

// endPaste makes a later Read return the marker that ends a paste.
// term.Terminal ignores the marker if no paste is in progress.
func (in *keyInput) endPaste() {
	in.pending = append(in.pending, "\x1b[201~"...)
}
