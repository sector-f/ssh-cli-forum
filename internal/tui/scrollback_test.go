package tui

import (
	"strings"
	"testing"
)

// TestViewRendersOnlyInput locks in the scrollback fix: output must not be
// rendered through View (that was the overwrite bug). View shows only the input.
func TestViewRendersOnlyInput(t *testing.T) {
	m := &sessionModel{}
	m.addOutput("a transcript line")
	if strings.Contains(m.View(), "a transcript line") {
		t.Fatalf("View rendered buffered output: %q", m.View())
	}
	if m.View() != m.input.View() {
		t.Fatalf("View = %q, want only the input view %q", m.View(), m.input.View())
	}
}

// TestDrainOutputClearsBuffer checks the flush contract: a non-empty buffer
// yields a command and is cleared; an empty buffer yields nil.
func TestDrainOutputClearsBuffer(t *testing.T) {
	m := &sessionModel{}
	if cmd := m.drainOutput(); cmd != nil {
		t.Fatalf("drainOutput with empty buffer returned a command, want nil")
	}
	m.addOutput("one")
	m.addOutput("two")
	cmd := m.drainOutput()
	if cmd == nil {
		t.Fatalf("drainOutput with buffered lines returned nil, want a command")
	}
	if len(m.output) != 0 {
		t.Fatalf("drainOutput did not clear the buffer: %q", m.output)
	}
}
