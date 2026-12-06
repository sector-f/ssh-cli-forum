package tui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func newKeyTestModel(t *testing.T) *sessionModel {
	return newTestForum(t, "alice").model("alice")
}

// Text that spells a key's name must be typed, not treated as that key. This
// arrives as one KeyRunes message on a non-bracketed paste or a laggy link.
func TestKeyNameTypedAsTextIsNotAKeypress(t *testing.T) {
	for _, word := range []string{"enter", "tab", "up", "down", "ctrl+c"} {
		m := newKeyTestModel(t)
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(word)})
		if m.input.Value() != word {
			t.Errorf("%q: input = %q, want the text typed", word, m.input.Value())
		}
		if len(m.commandHistory) != 0 {
			t.Errorf("%q: line was submitted: history %q", word, m.commandHistory)
		}
		if cmd != nil {
			if _, quit := cmd().(tea.QuitMsg); quit {
				t.Errorf("%q: quit the session", word)
			}
		}
	}
}

func TestEnterKeySubmitsTheLine(t *testing.T) {
	m := newKeyTestModel(t)
	m.input.SetValue("help")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.input.Value() != "" {
		t.Errorf("input = %q after enter, want it cleared", m.input.Value())
	}
	if len(m.commandHistory) != 1 || m.commandHistory[0] != "help" {
		t.Errorf("history = %q, want [help]", m.commandHistory)
	}
}
