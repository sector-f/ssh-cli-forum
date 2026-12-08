package shell

import (
	"fmt"
	"testing"
)

func TestHistoryIgnoresAddAndKeepsRecordedCommands(t *testing.T) {
	h := NewHistory()
	h.Add("the text of a post")
	if h.Len() != 0 {
		t.Fatalf("Add changed the history: Len() = %d, want 0", h.Len())
	}

	h.record("first")
	h.record("second")
	if h.Len() != 2 || h.At(0) != "second" || h.At(1) != "first" {
		t.Errorf("history = [%q %q] with Len() = %d, want [second first]", h.At(0), h.At(1), h.Len())
	}
}

func TestHistoryDropsTheOldestCommandAtTheLimit(t *testing.T) {
	h := NewHistory()
	for i := 1; i <= historyLimit; i++ {
		h.record(fmt.Sprintf("command %d", i))
	}
	if h.Len() != historyLimit || h.At(historyLimit-1) != "command 1" {
		t.Fatalf("Len() = %d and oldest = %q, want %d and %q", h.Len(), h.At(historyLimit-1), historyLimit, "command 1")
	}

	h.record("one more")
	if h.Len() != historyLimit {
		t.Errorf("Len() = %d after one more command, want %d", h.Len(), historyLimit)
	}
	if got := h.At(0); got != "one more" {
		t.Errorf("At(0) = %q, want %q", got, "one more")
	}
	if got, want := h.At(historyLimit-1), "command 2"; got != want {
		t.Errorf("oldest = %q, want %q", got, want)
	}
}
