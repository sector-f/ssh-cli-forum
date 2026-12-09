package app

import (
	"github.com/charmbracelet/ssh"
	"github.com/sector-f/ssh-cli-forum/internal/shell"
)

// newTerminal returns a line editor that talks to the SSH client, and keeps its
// size in step with the client's window.
func newTerminal(sess ssh.Session) *shell.Terminal {
	pty, windows, _ := sess.Pty() // activeterm middleware guarantees a PTY
	t := shell.NewTerminal(sess)
	go func() {
		<-sess.Context().Done()
		t.Close()
	}()
	t.SetEnvironment(append(sess.Environ(), "TERM="+pty.Term))
	_ = t.SetSize(pty.Window.Width, pty.Window.Height)
	go func() {
		for w := range windows { // closed when the session ends
			_ = t.SetSize(w.Width, w.Height)
		}
	}()
	return t
}
