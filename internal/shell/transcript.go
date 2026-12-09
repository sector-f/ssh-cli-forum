package shell

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// maxTranscriptLines is how many lines a transcript keeps. That is more than
// a window shows.
const maxTranscriptLines = 200

// transcript keeps the newest lines that the member's screen has shown, so
// that Edit can show them again after it clears the screen.
type transcript struct {
	// lines holds complete lines, oldest first.
	lines []string
	// partial holds the text after the last line break.
	partial string
}

// add records text that the screen showed. It splits the text at each "\n"
// and drops each "\r".
func (tr *transcript) add(text string) {
	parts := strings.Split(strings.ReplaceAll(text, "\r", ""), "\n")
	parts[0] = tr.partial + parts[0]
	end := len(parts) - 1
	tr.lines = append(tr.lines, parts[:end]...)
	tr.partial = parts[end]
	if extra := len(tr.lines) - maxTranscriptLines; extra > 0 {
		tr.lines = tr.lines[extra:]
	}
}

// last returns the newest complete lines that fit in rows rows of a window
// width columns wide, oldest first. When last reaches a line that needs more
// rows than remain, and at least one row remains, it adds the end of that line
// with "…" in front, so that the end fills at most the remaining rows, and
// then stops.
func (tr *transcript) last(width, rows int) []string {
	// The SSH client chooses the width, and it can send zero.
	width = max(width, 1)
	first := len(tr.lines)
	for first > 0 {
		line := tr.lines[first-1]
		lineWidth := ansi.StringWidth(line)
		height := max(1, (lineWidth+width-1)/width)
		if height > rows {
			if rows == 0 {
				break
			}
			cut := lineWidth - (rows*width - 1)
			end := ansi.TruncateLeft(line, cut, "…")
			if ansi.StringWidth(end) > rows*width {
				// The cut fell inside a wide character, which TruncateLeft keeps.
				end = ansi.TruncateLeft(line, cut+1, "…")
			}
			return append([]string{end}, tr.lines[first:]...)
		}
		rows -= height
		first--
	}
	return tr.lines[first:]
}
