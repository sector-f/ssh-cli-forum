package app

import (
	"sync"

	"github.com/charmbracelet/ssh"
	"github.com/ergochat/readline"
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
