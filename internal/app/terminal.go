package app

import (
	"sync"

	"github.com/charmbracelet/ssh"
	"github.com/ergochat/readline"
	"github.com/sector-f/ssh-cli-forum/internal/shell"
	"golang.org/x/term"
)

// newReadline returns a readline instance that talks to the SSH client. It
// overrides every terminal hook, because readline's default hooks inspect the
// server process's own terminal instead of the client's.
func newReadline(sess ssh.Session, cfg *readline.Config) (*readline.Instance, error) {
	pty, windows, _ := sess.Pty() // activeterm middleware guarantees a PTY
	var mu sync.Mutex
	width, height := pty.Window.Width, pty.Window.Height
	var onResize func()
	go func() {
		for w := range windows { // closed when the session ends
			mu.Lock()
			width, height = w.Width, w.Height
			callback := onResize
			mu.Unlock()
			if callback != nil {
				callback()
			}
		}
	}()
	cfg.Stdin, cfg.Stdout, cfg.Stderr = sess, sess, sess.Stderr()
	cfg.FuncIsTerminal = func() bool { return true }
	cfg.FuncMakeRaw = func() error { return nil } // the client's terminal is already raw
	cfg.FuncExitRaw = func() error { return nil }
	cfg.FuncGetSize = func() (int, int) {
		mu.Lock()
		defer mu.Unlock()
		return width, height
	}
	cfg.FuncOnWidthChanged = func(f func()) {
		mu.Lock()
		onResize = f
		mu.Unlock()
	}
	return readline.NewFromConfig(cfg)
}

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
