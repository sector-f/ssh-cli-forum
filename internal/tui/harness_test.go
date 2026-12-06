package tui

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
	"github.com/sector-f/ssh-cli-forum/internal/storage/sqlite"
)

// testForum is a real SQLite store (a temp file) with an administrator named
// admin and the given members. Tests run shell commands against it.
type testForum struct {
	t             *testing.T
	store         *sqlite.Store
	world         *service.WorldService
	conversations *service.ConversationService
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
		world:         service.NewWorldService(store, store, store),
		conversations: service.NewConversationService(store, store),
	}
}

// model returns a session model for one user, standing at the root.
func (f testForum) model(username string) *sessionModel {
	f.t.Helper()
	ctx := context.Background()
	user, err := f.store.GetUserByUsername(ctx, username)
	if err != nil {
		f.t.Fatal(err)
	}
	return newSessionModel(ctx, user, f.store, f.store, f.store, f.world, f.conversations)
}

// run executes one command line and returns what it printed.
func run(m *sessionModel, line string) string {
	m.output = nil
	m.execute(line)
	return strings.Join(m.output, "\n")
}

// compose types lines into an open composition and returns what that printed.
func compose(m *sessionModel, lines ...string) string {
	m.output = nil
	for _, line := range lines {
		m.handleComposition(line)
	}
	return strings.Join(m.output, "\n")
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
