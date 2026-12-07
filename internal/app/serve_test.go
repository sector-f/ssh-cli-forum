package app

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/charmbracelet/ssh"
	"go.uber.org/zap"
	gossh "golang.org/x/crypto/ssh"
)

// startSession connects to ln as a client and opens a shell, so the server runs
// its handler.
func startSession(t *testing.T, ln net.Listener) {
	t.Helper()
	client, err := gossh.Dial("tcp", ln.Addr().String(), &gossh.ClientConfig{
		User:            "tester",
		HostKeyCallback: gossh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	session, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Shell(); err != nil {
		t.Fatal(err)
	}
}

// receive waits for a value from ch, and fails the test if none arrives.
func receive[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

func TestServeClosesConnectionsAndWaitsForSessionsToFinish(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var running sessions
	started, finished := make(chan struct{}), make(chan struct{})
	server := &ssh.Server{Handler: trackSessions(&running)(func(sess ssh.Session) {
		defer close(finished) // deferred code that a killed process would never run
		close(started)
		<-sess.Context().Done()
	})}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serve(ctx, zap.NewNop(), server, ln, &running, 10*time.Second) }()

	startSession(t, ln)
	receive(t, started, "the session handler to start")
	cancel()
	if err := receive(t, done, "serve to return"); err != nil {
		t.Fatalf("serve returned %v, want nil", err)
	}
	select {
	case <-finished:
	default:
		t.Error("serve returned before the session handler's deferred code ran")
	}
}

func TestServeGivesUpWaitingAfterTheGracePeriod(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var running sessions
	started, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	server := &ssh.Server{Handler: trackSessions(&running)(func(ssh.Session) {
		close(started)
		<-release // a handler that ignores the shutdown
	})}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serve(ctx, zap.NewNop(), server, ln, &running, 20*time.Millisecond) }()

	startSession(t, ln)
	receive(t, started, "the session handler to start")
	cancel()
	if err := receive(t, done, "serve to return"); err != nil {
		t.Fatalf("serve returned %v, want nil", err)
	}
}

func TestSessionsTurnAwayNewSessionsOnceClosed(t *testing.T) {
	var running sessions
	if !running.start() {
		t.Fatal("start refused a session before close")
	}
	running.done()
	<-running.close()
	if running.start() {
		t.Error("start accepted a session after close")
	}
}

func TestSessionsCloseWaitsForRunningSessions(t *testing.T) {
	var running sessions
	if !running.start() {
		t.Fatal("start refused a session before close")
	}
	finished := running.close()
	select {
	case <-finished:
		t.Fatal("close's channel was closed while a session was running")
	default:
	}
	running.done()
	receive(t, finished, "the channel to close after the session ended")
}

func TestTrackSessionsDoesNotRunAHandlerAfterClose(t *testing.T) {
	var running sessions
	ran := false
	handler := trackSessions(&running)(func(ssh.Session) { ran = true })

	handler(nil)
	if !ran {
		t.Fatal("the handler did not run before close")
	}
	ran = false
	<-running.close()
	handler(nil) // a late session, which the middleware never touches
	if ran {
		t.Error("the handler ran after close")
	}
}
