package shell

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
	"github.com/sector-f/ssh-cli-forum/internal/storage/sqlite"
)

// testForum is a real SQLite store (a temp file) with an administrator named
// admin and the given members. Tests run shell commands against it.
type testForum struct {
	t     *testing.T
	store *sqlite.Store
	forum *service.Forum
}

func newTestForum(t *testing.T, members ...string) testForum {
	t.Helper()
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	must(store.Migrate())
	must(store.BootstrapAdmin(ctx, "admin", []byte("admin-key")))
	for _, name := range members {
		must(store.CreateInvite(ctx, name+"-invite", time.Now().Add(time.Hour)))
		must(store.CreateUser(ctx, name, []byte(name+"-key"), name+"-invite", service.RoleMember))
	}
	return testForum{
		t: t, store: store,
		forum: service.NewForum(store),
	}
}

// syncBuffer is an output buffer that a room-event goroutine may write to while
// a test reads it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// take returns what was written since the last call, without the final newline.
func (b *syncBuffer) take() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	text := strings.TrimSuffix(b.buf.String(), "\n")
	b.buf.Reset()
	return text
}

// model returns a session model for one user, standing at the root. Its command
// output and its room events go to separate buffers.
func (f testForum) model(username string) *shell {
	f.t.Helper()
	ctx := context.Background()
	session, err := f.forum.SessionFor(ctx, username)
	if err != nil {
		f.t.Fatal(err)
	}
	user, err := session.Me(ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	// runShell registers each connection the same way.
	f.t.Cleanup(f.forum.Connect(user.ID).Close)
	m := newShell(session, user, time.Time{})
	m.out, m.events = &syncBuffer{}, &syncBuffer{}
	m.readLine = typing()
	m.readText = m.readLine
	// A room's event goroutine outlives a test unless it is told to stop.
	f.t.Cleanup(m.leaveRoom)
	return m
}

// typing returns a readLine that types the given lines, then reports the end of
// input, as Ctrl-D would.
func typing(lines ...string) func(string) (string, error) {
	return func(string) (string, error) {
		if len(lines) == 0 {
			return "", io.EOF
		}
		line := lines[0]
		lines = lines[1:]
		return line, nil
	}
}

// scriptedEditor returns an editText that reads a body with readLine, up to a
// line that holds only ".". It cancels for a line that holds only "/cancel", or
// when the lines run out. It lets tests script a body line by line. Members use
// the editor.
func scriptedEditor(readLine func(string) (string, error)) func(context.Context, string, int) (string, bool) {
	return func(context.Context, string, int) (string, bool) {
		var lines []string
		for {
			line, err := readLine("")
			if err != nil || line == "/cancel" {
				return "", false
			}
			if line == "." {
				return strings.Join(lines, "\n"), true
			}
			lines = append(lines, line)
		}
	}
}

// take returns what the model's commands printed since the last call.
func take(m *shell) string { return m.out.(*syncBuffer).take() }

// takeEvents returns what the model's room printed since the last call.
func takeEvents(m *shell) string { return m.events.(*syncBuffer).take() }

// run executes one command line and returns what it printed.
func run(m *shell, line string) string {
	take(m)
	m.execute(context.Background(), line)
	return take(m)
}

// runTyping executes one command line that asks for more input, answers it with
// the given lines, and returns everything printed.
func runTyping(m *shell, line string, input ...string) string {
	m.readLine = typing(input...)
	m.readText = m.readLine
	editText := m.editText
	m.editText = scriptedEditor(m.readLine)
	defer func() {
		m.readLine = typing()
		m.readText = m.readLine
		m.editText = editText
	}()
	return run(m, line)
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
