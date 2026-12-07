package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
	"github.com/sector-f/ssh-cli-forum/internal/storage/sqlite"
	"go.uber.org/zap"
	gossh "golang.org/x/crypto/ssh"
)

// openSignupSession connects to addr as the signup user with a new key, and
// asks for a pty and a shell. It never reads what the server sends, so it
// never answers a terminal query. It returns the session, with the shell
// already started.
func openSignupSession(t *testing.T, addr string) *gossh.Session {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := gossh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	client, err := gossh.Dial("tcp", addr, &gossh.ClientConfig{
		User:            service.SignupUsername,
		Auth:            []gossh.AuthMethod{gossh.PublicKeys(signer)},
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
	if err := session.RequestPty("xterm", 24, 80, gossh.TerminalModes{}); err != nil {
		t.Fatalf("pty request: %v", err)
	}
	return session
}

func TestAFloodedSignupPromptEndsOnlyThatSession(t *testing.T) {
	dir := t.TempDir()
	store, err := sqlite.Open(filepath.Join(dir, "forum.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	forum := service.NewForum(store)

	var running sessions
	server, err := newServer(Config{HostKeyPath: filepath.Join(dir, "host_key")}, zap.NewNop(), forum, &running)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- serve(ctx, zap.NewNop(), server, ln, &running, shutdownGrace) }()
	t.Cleanup(func() {
		cancel()
		<-served
	})

	flooded := openSignupSession(t, ln.Addr().String())
	stdin, err := flooded.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := flooded.Shell(); err != nil {
		t.Fatalf("shell request: %v", err)
	}
	if _, err := stdin.Write([]byte(strings.Repeat("a", 140000) + "\x03")); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() {
		_ = flooded.Wait() // an error such as a missing exit status is fine
		close(ended)
	}()
	receive(t, ended, "the server to end the flooded session")

	second := openSignupSession(t, ln.Addr().String())
	if err := second.Shell(); err != nil {
		t.Fatalf("shell request on a second session: %v", err)
	}
}
