package tui

import (
	"fmt"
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

// TestDrainOutputPrintsOneBatchAtATime locks in the ordering fix: while a print
// batch is in flight, further output buffers instead of starting a second,
// racing batch; completion (outputFlushedMsg) releases it. This is what keeps a
// burst of output (e.g. a large paste) from printing out of order.
func TestDrainOutputPrintsOneBatchAtATime(t *testing.T) {
	m := &sessionModel{}
	m.addOutput("first")
	if cmd := m.drainOutput(); cmd == nil {
		t.Fatalf("first drainOutput returned nil, want a print command")
	}
	if !m.printing {
		t.Fatalf("drainOutput did not mark a batch in flight")
	}

	// A second drain while the first batch is in flight must not print; the new
	// line waits in the buffer.
	m.addOutput("second")
	if cmd := m.drainOutput(); cmd != nil {
		t.Fatalf("drainOutput started a second batch while one was in flight")
	}
	if len(m.output) != 1 || m.output[0] != "second" {
		t.Fatalf("buffered output = %q, want [second]", m.output)
	}

	// Completion releases the buffered line.
	if _, cmd := m.Update(outputFlushedMsg{}); cmd == nil {
		t.Fatalf("after flush completion, buffered output was not drained")
	}
	if len(m.output) != 0 {
		t.Fatalf("output not drained after completion: %q", m.output)
	}
}

// TestRecordCommandBoundsHistory checks that command history cannot grow without
// bound over a long-lived session.
func TestRecordCommandBoundsHistory(t *testing.T) {
	m := &sessionModel{}
	for i := 0; i < maxCommandHistory+500; i++ {
		m.recordCommand(fmt.Sprintf("cmd-%d", i))
	}
	if len(m.commandHistory) != maxCommandHistory {
		t.Fatalf("history length = %d, want capped at %d", len(m.commandHistory), maxCommandHistory)
	}
	if got, want := m.commandHistory[len(m.commandHistory)-1], fmt.Sprintf("cmd-%d", maxCommandHistory+499); got != want {
		t.Fatalf("newest history entry = %q, want %q", got, want)
	}
	if got, want := m.commandHistory[0], fmt.Sprintf("cmd-%d", 500); got != want {
		t.Fatalf("oldest retained entry = %q, want %q", got, want)
	}
}
