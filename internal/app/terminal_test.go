package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
	"github.com/sector-f/ssh-cli-forum/internal/storage/sqlite"
	"go.uber.org/zap"
	gossh "golang.org/x/crypto/ssh"
)

// startForumWithMembers runs the real server on a local port, with a temp-file
// database that holds the given members. It returns the server's address and
// each member's key.
func startForumWithMembers(t *testing.T, names ...string) (addr string, keys map[string]gossh.Signer) {
	t.Helper()
	dir := t.TempDir()
	store, err := sqlite.Open(filepath.Join(dir, "forum.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	keys = make(map[string]gossh.Signer)
	for _, name := range names {
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		signer, err := gossh.NewSignerFromKey(key)
		if err != nil {
			t.Fatal(err)
		}
		keys[name] = signer
		invite := name + "-invite"
		if err := store.CreateInvite(ctx, invite, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := store.CreateUser(ctx, name, signer.PublicKey().Marshal(), invite, service.RoleMember); err != nil {
			t.Fatal(err)
		}
	}

	var running sessions
	server, err := newServer(Config{HostKeyPath: filepath.Join(dir, "host_key")}, zap.NewNop(), service.NewForum(store), &running)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serveCtx, cancel := context.WithCancel(ctx)
	served := make(chan error, 1)
	go func() { served <- serve(serveCtx, zap.NewNop(), server, ln, &running, shutdownGrace) }()
	t.Cleanup(func() {
		cancel()
		<-served
	})
	return ln.Addr().String(), keys
}

// clientTerminal is a member's SSH session, as a terminal that never answers a
// query. It collects everything the server writes.
type clientTerminal struct {
	stdin   io.Writer
	session *gossh.Session
	// changed holds a value when output has grown since waitFor last looked.
	changed chan struct{}

	mu  sync.Mutex
	out strings.Builder
}

// connectAs opens a pty and a shell as the named member.
func connectAs(t *testing.T, addr, name string, key gossh.Signer) *clientTerminal {
	t.Helper()
	client, err := gossh.Dial("tcp", addr, &gossh.ClientConfig{
		User:            name,
		Auth:            []gossh.AuthMethod{gossh.PublicKeys(key)},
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
	stdin, err := session.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Shell(); err != nil {
		t.Fatalf("shell request: %v", err)
	}

	c := &clientTerminal{stdin: stdin, session: session, changed: make(chan struct{}, 1)}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := stdout.Read(buf)
			if n > 0 {
				c.mu.Lock()
				c.out.Write(buf[:n])
				c.mu.Unlock()
				select {
				case c.changed <- struct{}{}:
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return c
}

// send types text, which includes "\r" for each Enter.
func (c *clientTerminal) send(t *testing.T, text string) {
	t.Helper()
	if _, err := io.WriteString(c.stdin, text); err != nil {
		t.Fatal(err)
	}
}

// waitFor returns once the server's output contains want. It fails the test if
// that takes more than 10 seconds.
func (c *clientTerminal) waitFor(t *testing.T, want string) {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		c.mu.Lock()
		found := strings.Contains(c.out.String(), want)
		output := c.out.String()
		c.mu.Unlock()
		if found {
			return
		}
		select {
		case <-c.changed:
		case <-timeout:
			t.Fatalf("timed out waiting for %q in the output:\n%q", want, output)
		}
	}
}

func TestTypingWorksWithoutTerminalReplies(t *testing.T) {
	addr, keys := startForumWithMembers(t, "alice")
	alice := connectAs(t, addr, "alice", keys["alice"])

	alice.send(t, "whoami\r")
	alice.waitFor(t, "(member)")

	alice.send(t, "exit\r")
	ended := make(chan struct{})
	go func() {
		_ = alice.session.Wait() // an error such as a missing exit status is fine
		close(ended)
	}()
	receive(t, ended, "the session to end after exit")
}

func TestRoomEventsArriveWhileTheMemberIsAtThePrompt(t *testing.T) {
	addr, keys := startForumWithMembers(t, "alice", "bob")
	alice := connectAs(t, addr, "alice", keys["alice"])
	bob := connectAs(t, addr, "bob", keys["bob"])

	bob.send(t, "cd /chat\r")
	bob.waitFor(t, "bob@community:/chat> ")
	alice.send(t, "cd /chat\r")
	alice.waitFor(t, "alice@community:/chat> ")
	bob.waitFor(t, "* alice enters.") // alice is in the room, and bob sits at the prompt

	alice.send(t, "say hi\r")
	bob.waitFor(t, "alice: hi")
}

func TestCtrlCAtThePromptDiscardsTheLine(t *testing.T) {
	addr, keys := startForumWithMembers(t, "alice")
	alice := connectAs(t, addr, "alice", keys["alice"])

	// If Ctrl-C ran the line, or ended the session, whoami would never answer.
	alice.send(t, "exit\x03")
	alice.send(t, "whoami\r")
	alice.waitFor(t, "(member)")
}

// startMessage runs msg up to the point where the editor is open.
func startMessage(t *testing.T, member *clientTerminal, to string) {
	t.Helper()
	member.send(t, "msg "+to+"\r")
	member.waitFor(t, "Subject: ")
	member.send(t, "Hello\r")
	member.waitFor(t, "Esc cancel")
}

func TestCtrlCCancelsAMessageAndKeepsTheSession(t *testing.T) {
	addr, keys := startForumWithMembers(t, "alice", "bob")
	alice := connectAs(t, addr, "alice", keys["alice"])

	startMessage(t, alice, "bob")
	alice.send(t, "half a line\x03")
	alice.waitFor(t, "Discard this draft?")
	alice.send(t, "y")
	alice.waitFor(t, "Cancelled.")

	alice.send(t, "whoami\r")
	alice.waitFor(t, "(member)")
}

func TestCtrlDSendsAMessage(t *testing.T) {
	addr, keys := startForumWithMembers(t, "alice", "bob")
	alice := connectAs(t, addr, "alice", keys["alice"])

	startMessage(t, alice, "bob")
	alice.send(t, "Hello there\x04")
	alice.waitFor(t, "Message sent.")

	alice.send(t, "whoami\r")
	alice.waitFor(t, "(member)")
}

func TestTheEditorShowsASelectionInReverseVideo(t *testing.T) {
	addr, keys := startForumWithMembers(t, "alice", "bob")
	alice := connectAs(t, addr, "alice", keys["alice"])

	startMessage(t, alice, "bob")
	alice.send(t, "ab\x1b[1;2D") // Shift-Left selects the b.
	alice.waitFor(t, "\x1b[7m")
}

func TestCtrlDOnAnEmptyPromptDisconnects(t *testing.T) {
	addr, keys := startForumWithMembers(t, "alice")
	alice := connectAs(t, addr, "alice", keys["alice"])

	alice.send(t, "whoami\r")
	alice.waitFor(t, "(member)")
	alice.send(t, "\x04")
	ended := make(chan struct{})
	go func() {
		_ = alice.session.Wait() // an error such as a missing exit status is fine
		close(ended)
	}()
	receive(t, ended, "the session to end after Ctrl-D")
}
