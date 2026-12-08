package shell

import (
	"errors"
	"io"
	"strings"
	"testing"
)

// keystrokes is a member's input. Each Read returns the next string, as an SSH
// client sends what the member types a little at a time.
type keystrokes []string

func (k *keystrokes) Read(p []byte) (int, error) {
	if len(*k) == 0 {
		return 0, io.EOF
	}
	n := copy(p, (*k)[0])
	(*k)[0] = (*k)[0][n:]
	if (*k)[0] == "" {
		*k = (*k)[1:]
	}
	return n, nil
}

func (k *keystrokes) Write(p []byte) (int, error) { return len(p), nil }

type readResult struct {
	line string
	err  error
}

func TestTerminalReadLine(t *testing.T) {
	tests := []struct {
		name  string
		input keystrokes
		want  []readResult
	}{
		{
			name:  "Ctrl-C interrupts the line, and the next line still reads",
			input: keystrokes{"exit", "\x03", "pwd\r"},
			want:  []readResult{{"", ErrInterrupted}, {"pwd", nil}, {"", io.EOF}},
		},
		{
			name:  "keys that arrive with the Ctrl-C are kept",
			input: keystrokes{"exit\x03pwd\rls\r"},
			want:  []readResult{{"", ErrInterrupted}, {"pwd", nil}, {"ls", nil}},
		},
		{
			name:  "Ctrl-C interrupts a line that is too long to grow",
			input: keystrokes{strings.Repeat("a", 5000), "\x03", "pwd\r"},
			want:  []readResult{{"", ErrInterrupted}, {"pwd", nil}},
		},
		{
			name:  "Ctrl-D on an empty line is the end of input, and the next line still reads",
			input: keystrokes{"\x04", "pwd\r"},
			want:  []readResult{{"", io.EOF}, {"pwd", nil}},
		},
		{
			name:  "Ctrl-D deletes the character under the cursor",
			input: keystrokes{"abc\x1b[D\x1b[D\x04\r"},
			want:  []readResult{{"ac", nil}},
		},
		{
			name:  "Ctrl-D at the end of a line does nothing",
			input: keystrokes{"ab\x04\r"},
			want:  []readResult{{"ab", nil}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			term := NewTerminal(&test.input)
			for i, want := range test.want {
				line, err := term.ReadLine("> ")
				if line != want.line || !errors.Is(err, want.err) {
					t.Fatalf("read %d = %q, %v; want %q, %v", i+1, line, err, want.line, want.err)
				}
			}
		})
	}
}

func TestTerminalPassesOtherKeysToComplete(t *testing.T) {
	input := keystrokes{"ab\t\r"}
	term := NewTerminal(&input)
	term.complete = func(line string, pos int, key rune) (string, int, bool) {
		if key != '\t' {
			return "", 0, false
		}
		return line + "c", pos + 1, true
	}
	if line, err := term.ReadLine("> "); line != "abc" || err != nil {
		t.Fatalf("ReadLine() = %q, %v; want \"abc\", nil", line, err)
	}
}
