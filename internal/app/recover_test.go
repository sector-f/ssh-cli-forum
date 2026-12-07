package app

import (
	"net"
	"testing"

	"github.com/charmbracelet/ssh"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// fakeSession implements ssh.Session by embedding the interface, so only the
// methods recoverPanics calls are available.
type fakeSession struct {
	ssh.Session
}

func (fakeSession) User() string { return "alice" }

func (fakeSession) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 4000}
}

func TestRecoverPanicsLogsAPanicAndReturns(t *testing.T) {
	core, logs := observer.New(zap.ErrorLevel)
	handler := recoverPanics(zap.New(core))(func(ssh.Session) { panic("boom") })

	handler(fakeSession{}) // fails the test by panicking if recoverPanics lets it through

	entries := logs.FilterMessage("Session panicked").All()
	if len(entries) != 1 {
		t.Fatalf("got %d \"Session panicked\" entries, want 1", len(entries))
	}
	if got := entries[0].ContextMap()["user"]; got != "alice" {
		t.Errorf("logged user %v, want alice", got)
	}
}
