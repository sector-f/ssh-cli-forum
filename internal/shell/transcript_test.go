package shell

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestTranscriptJoinsTextIntoLines(t *testing.T) {
	var tr transcript
	tr.add("ab")
	tr.add("c\r\nd\r\n")
	if want := []string{"abc", "d"}; !slices.Equal(tr.lines, want) {
		t.Errorf("lines = %q, want %q", tr.lines, want)
	}
}

func TestTranscriptKeepsOnlyTheNewestLines(t *testing.T) {
	var tr transcript
	for i := range maxTranscriptLines + 1 {
		tr.add(strconv.Itoa(i) + "\n")
	}
	first, last := tr.lines[0], tr.lines[len(tr.lines)-1]
	if len(tr.lines) != maxTranscriptLines || first != "1" || last != strconv.Itoa(maxTranscriptLines) {
		t.Errorf("kept %d lines, from %q to %q", len(tr.lines), first, last)
	}
}

func TestTranscriptLastCountsTheRowsThatLinesTake(t *testing.T) {
	tests := []struct {
		name string
		text string
		rows int
		want []string
	}{
		{"a long line that doesn't fit", "aaaaaaaaaaaa\nb\nc\n", 3, []string{"…" + strings.Repeat("a", 9), "b", "c"}},
		{"the end of a long line fills the remaining rows", strings.Repeat("a", 44) + "\nb\n", 3, []string{"…" + strings.Repeat("a", 19), "b"}},
		{"wide characters take two rows", "\n日本語日本語\n", 2, []string{"日本語日本語"}},
		{"an empty line takes one row", "\n日本語日本語\n", 3, []string{"", "日本語日本語"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var tr transcript
			tr.add(test.text)
			if got := tr.last(10, test.rows); !slices.Equal(got, test.want) {
				t.Errorf("last(10, %d) = %q, want %q", test.rows, got, test.want)
			}
		})
	}
}

func TestTranscriptLastShowsTheEndOfAWideLine(t *testing.T) {
	var tr transcript
	tr.add(strings.Repeat("日", 30) + "\n")
	got := tr.last(10, 2)
	if len(got) != 1 || ansi.StringWidth(got[0]) > 20 || !strings.HasPrefix(got[0], "…") {
		t.Errorf("last(10, 2) = %q, want one line of at most 20 columns that starts with an ellipsis", got)
	}
}
