package shell

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

var (
	ctrlD  = tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl}
	escape = tea.KeyPressMsg{Code: tea.KeyEscape}
)

// press sends msg to e, and returns the editor after it and the command that
// the editor asked for.
func press(e editor, msg tea.Msg) (editor, tea.Cmd) {
	model, cmd := e.Update(msg)
	return model.(editor), cmd
}

// typeText presses one key for each character of text.
func typeText(e editor, text string) editor {
	for _, r := range text {
		e, _ = press(e, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return e
}

// checkQuit fails the test unless cmd tells Bubble Tea to quit.
func checkQuit(t *testing.T, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		t.Fatal("the editor returned no command, want tea.Quit")
	}
	if msg := cmd(); msg != (tea.QuitMsg{}) {
		t.Fatalf("the editor's command returned %#v, want tea.QuitMsg", msg)
	}
}

func TestCtrlDSendsTheTypedDraft(t *testing.T) {
	e := typeText(newEditor("post", 100, 80, 24), "hello")
	e, cmd := press(e, ctrlD)
	checkQuit(t, cmd)
	if got := e.text.Value(); got != "hello" || e.result != sent {
		t.Errorf("value = %q, result = %v; want \"hello\", sent", got, e.result)
	}
}

func TestTheEditorKeepsPastedText(t *testing.T) {
	e, _ := press(newEditor("post", 100, 80, 24), tea.PasteMsg{Content: "first\n.\n/cancel\n\tindented"})
	if got, want := e.text.Value(), "first\n.\n/cancel\n    indented"; got != want {
		t.Errorf("value = %q, want %q", got, want)
	}
}

func TestTabInTheEditorInsertsFourSpaces(t *testing.T) {
	e, _ := press(newEditor("post", 100, 80, 24), tea.KeyPressMsg{Code: tea.KeyTab})
	if got := e.text.Value(); got != "    " {
		t.Errorf("value = %q, want four spaces", got)
	}
}

func TestEscCancelsAnEmptyDraft(t *testing.T) {
	e, cmd := press(newEditor("post", 100, 80, 24), escape)
	checkQuit(t, cmd)
	if e.result != cancelled {
		t.Errorf("result = %v, want cancelled", e.result)
	}
}

func TestEscAsksBeforeItDiscardsADraft(t *testing.T) {
	e := typeText(newEditor("post", 100, 80, 24), "draft")
	e, cmd := press(e, escape)
	if !e.confirming || cmd != nil || e.result != editing {
		t.Fatalf("after Esc: confirming = %v, result = %v; want true, editing", e.confirming, e.result)
	}
	e = typeText(e, "n")
	if got := e.text.Value(); got != "draft" || e.confirming || e.result != editing {
		t.Fatalf("after n: value = %q, confirming = %v, result = %v; want \"draft\", false, editing", got, e.confirming, e.result)
	}
	e, _ = press(e, escape)
	e, cmd = press(e, tea.KeyPressMsg{Code: 'y', Text: "y"})
	checkQuit(t, cmd)
	if e.result != cancelled {
		t.Errorf("result = %v, want cancelled", e.result)
	}
}

// This test protects the server's clipboard.
func TestCtrlVDoesNothing(t *testing.T) {
	e := typeText(newEditor("post", 100, 80, 24), "draft")
	e, cmd := press(e, tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl})
	if got := e.text.Value(); got != "draft" || cmd != nil {
		t.Errorf("value = %q, command is nil = %v; want \"draft\", true", got, cmd == nil)
	}
}

func TestTheEditorStopsAtItsLimit(t *testing.T) {
	e := typeText(newEditor("post", 3, 80, 24), "abcd")
	if got := e.text.Value(); got != "abc" {
		t.Errorf("value = %q, want \"abc\"", got)
	}
}

func TestTheEditorsLastLineNamesTheKeys(t *testing.T) {
	e := typeText(newEditor("post", 20000, 80, 24), "hi")
	lines := strings.Split(e.View().Content, "\n")
	last := lines[len(lines)-1]
	for _, want := range []string{"Ctrl-D post", "2/20000 characters"} {
		if !strings.Contains(last, want) {
			t.Errorf("last line = %q, want it to contain %q", last, want)
		}
	}
}

func TestTheEditorFollowsTheWindowHeight(t *testing.T) {
	e, _ := press(newEditor("post", 100, 80, 24), tea.WindowSizeMsg{Width: 80, Height: 10})
	if e.text.MaxHeight != 4 {
		t.Errorf("MaxHeight = %d, want 4", e.text.MaxHeight)
	}
}

func TestARestartStopsTheEditorAndKeepsTheDraft(t *testing.T) {
	e := typeText(newEditor("post", 100, 80, 24), "abc")
	e, cmd := press(e, restartEditor{})
	checkQuit(t, cmd)
	if got := e.text.Value(); got != "abc" || e.result != restarting {
		t.Errorf("value = %q, result = %v; want \"abc\", restarting", got, e.result)
	}
}

func TestARestartDoesNotUndoCtrlD(t *testing.T) {
	e := typeText(newEditor("post", 100, 80, 24), "abc")
	e, _ = press(e, ctrlD)
	e, _ = press(e, restartEditor{})
	if e.result != sent {
		t.Errorf("result = %v, want sent", e.result)
	}
}
