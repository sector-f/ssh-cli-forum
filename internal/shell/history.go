package shell

// historyLimit is the number of commands that a History keeps.
const historyLimit = 1000

// History is the list of commands that the up and down arrows bring back. It
// implements term.History. term.Terminal calls Add for every line it reads,
// including the text of posts and messages, so Add does nothing. The shell
// calls record for each command instead.
type History struct {
	// entries holds the commands from oldest to newest.
	entries []string
	// hidden makes the history look empty to term.Terminal, so the arrows bring
	// nothing back.
	hidden bool
}

// NewHistory returns an empty History.
func NewHistory() *History {
	return &History{}
}

// Add does nothing.
func (h *History) Add(string) {}

// record adds a command as the newest entry. If the history already holds
// historyLimit commands, record drops the oldest one.
func (h *History) record(line string) {
	if len(h.entries) == historyLimit {
		h.entries = h.entries[1:]
	}
	h.entries = append(h.entries, line)
}

// Len returns the number of commands in the history, or 0 if the history is
// hidden.
func (h *History) Len() int {
	if h.hidden {
		return 0
	}
	return len(h.entries)
}

// At returns a command from the history. Index 0 is the newest command.
func (h *History) At(idx int) string {
	return h.entries[len(h.entries)-1-idx]
}
