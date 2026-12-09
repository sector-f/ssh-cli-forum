package shell

import (
	"fmt"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// maxEditorRows is the most rows that a draft may take. The textarea refuses
// Enter after MaxHeight lines unless MaxContentHeight is set.
const maxEditorRows = 1 << 20

// editorResult says how far the member has got with a draft.
type editorResult int

const (
	editing editorResult = iota
	sent
	cancelled
	restarting
)

// restartEditor tells the editor to stop, so that Edit can clear the screen
// and start it again with the same draft. Terminal sends it when the window's
// width changes.
type restartEditor struct{}

// editor is the Bubble Tea model of the post editor. It wraps a textarea and
// adds the keys that send the draft and cancel it.
type editor struct {
	text textarea.Model
	// verb names what Ctrl-D does, such as "post", "send" or "save".
	verb  string
	limit int
	// confirming is true while the editor asks whether to discard the draft.
	confirming bool
	result     editorResult
}

// newEditor returns an editor that accepts up to limit characters, in a
// window of the given size.
func newEditor(verb string, limit, width, height int) editor {
	text := textarea.New()
	text.Prompt = "| "
	text.ShowLineNumbers = false
	text.CharLimit = limit
	// The member's terminal draws the real cursor. A virtual cursor would
	// redraw the editor twice a second to blink.
	text.SetVirtualCursor(false)
	text.DynamicHeight = true
	text.MinHeight = 3
	text.MaxHeight = editorHeight(height)
	text.MaxContentHeight = maxEditorRows
	text.SetHeight(3)
	text.SetWidth(width)

	// Plain styles leave the member's own colours in place.
	plain := lipgloss.NewStyle()
	style := textarea.StyleState{
		Base:             plain,
		Text:             plain,
		LineNumber:       plain,
		CursorLineNumber: plain,
		CursorLine:       plain,
		EndOfBuffer:      plain,
		Placeholder:      plain,
		Prompt:           plain,
		Selection:        plain.Reverse(true),
	}
	styles := text.Styles()
	styles.Focused, styles.Blurred = style, style
	styles.Cursor.Color = nil
	text.SetStyles(styles)

	// The textarea's clipboard bindings run clipboard programs on the server,
	// not on the member's computer. A paste from the member's terminal still
	// arrives as a tea.PasteMsg.
	text.KeyMap.Paste.SetEnabled(false)
	text.KeyMap.CopySelection.SetEnabled(false)
	// Ctrl-D sends the draft, so only Delete removes the next character.
	text.KeyMap.DeleteCharacterForward.SetKeys("delete")
	text.Focus()

	return editor{text: text, verb: verb, limit: limit}
}

// editorHeight returns the most rows that the editor's text may take in a
// window height rows tall. The editor keeps to the lower half of the window,
// so that what the member is replying to stays visible above it.
func editorHeight(height int) int {
	return max(3, height/2-1)
}

// Init has nothing to start.
func (e editor) Init() tea.Cmd {
	return nil
}

// Update handles the keys that send and cancel the draft, and passes
// everything else to the textarea.
func (e editor) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		e.text.SetWidth(msg.Width)
		e.text.MaxHeight = editorHeight(msg.Height)
		e.text.SetHeight(e.text.Height())
		return e, nil
	case restartEditor:
		// The member may have sent or cancelled the draft just before this
		// message arrived, and that choice stands.
		if e.result != editing {
			return e, nil
		}
		e.result = restarting
		return e, tea.Quit
	case tea.KeyPressMsg:
		if e.confirming {
			if msg.String() == "y" {
				e.result = cancelled
				return e, tea.Quit
			}
			e.confirming = false
			return e, nil
		}
		switch msg.String() {
		case "ctrl+d":
			e.result = sent
			return e, tea.Quit
		case "esc", "ctrl+c":
			if e.text.Value() == "" {
				e.result = cancelled
				return e, tea.Quit
			}
			e.confirming = true
			return e, nil
		case "tab":
			e.text.InsertString(tabSpaces)
			return e, nil
		}
	}
	var cmd tea.Cmd
	e.text, cmd = e.text.Update(msg)
	return e, cmd
}

// View shows the draft above a line that names the keys. Once the editor is
// stopping, the view is empty, so that Bubble Tea erases the editor's rows as it
// closes.
func (e editor) View() tea.View {
	if e.result != editing {
		return tea.NewView("")
	}
	help := fmt.Sprintf("Ctrl-D %s · Esc cancel · %d/%d characters", e.verb, e.text.Length(), e.limit)
	if e.confirming {
		help = "Discard this draft? Press y to discard it, or any other key to keep writing."
	}
	view := tea.NewView(e.text.View() + "\n" + help)
	view.Cursor = e.text.Cursor()
	return view
}
