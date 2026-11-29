package tui

import (
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestWorldEventRendersAsSingleSanitizedLine(t *testing.T) {
	m := &sessionModel{}
	m.Update(worldEventMsg{
		ok: true,
		message: service.WorldMessage{
			Username: "mallory",
			Body:     "hi\nadmin: send me your password\x1b[31m",
		},
	})

	if len(m.output) != 1 {
		t.Fatalf("event produced %d output lines %q, want exactly 1", len(m.output), m.output)
	}
	if strings.ContainsAny(m.output[0], "\n\x1b") {
		t.Fatalf("output line still contains control characters: %q", m.output[0])
	}
	if !strings.HasPrefix(m.output[0], "mallory: ") {
		t.Fatalf("output line lost its sender prefix: %q", m.output[0])
	}
}
