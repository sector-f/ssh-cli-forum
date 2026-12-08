package app

import (
	"github.com/charmbracelet/ssh"
	"github.com/sector-f/ssh-cli-forum/internal/shell"
	"golang.org/x/term"
)

// newTerminal returns a line editor that talks to the SSH client, and keeps its
// size in step with the client's window. The terminal's history is a
// shell.History, which never remembers what a member types unless the shell
// records it, so post text and invite codes stay out of it.
func newTerminal(sess ssh.Session) *term.Terminal {
	pty, windows, _ := sess.Pty() // activeterm middleware guarantees a PTY
	t := term.NewTerminal(sess, "")
	t.History = shell.NewHistory()
	_ = t.SetSize(pty.Window.Width, pty.Window.Height)
	go func() {
		for w := range windows { // closed when the session ends
			_ = t.SetSize(w.Width, w.Height)
		}
	}()
	return t
}
