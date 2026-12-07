package shell

import (
	"bytes"
	"strings"
	"text/tabwriter"
)

// columns aligns rows of cells into columns that are two spaces apart, and
// returns one line for each row. A row can have fewer cells than the others,
// such as a group heading in help, without breaking the alignment of the rows
// around it.
func columns(rows [][]string) []string {
	if len(rows) == 0 {
		return nil
	}
	var buf bytes.Buffer
	w := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
	for _, row := range rows {
		// tabwriter aligns a column only across lines that all end a cell in it,
		// so every cell, including the last, is followed by a tab.
		for _, cell := range row {
			w.Write([]byte(strings.ReplaceAll(cell, "\t", " ") + "\t"))
		}
		w.Write([]byte("\n"))
	}
	w.Flush()

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " ")
	}
	return lines
}

// writeColumns prints rows lined up by columns.
func (sh *shell) writeColumns(rows [][]string) {
	for _, line := range columns(rows) {
		sh.addOutput(line)
	}
}
