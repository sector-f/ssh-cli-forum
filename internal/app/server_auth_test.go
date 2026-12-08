package app

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/charmbracelet/ssh"
	"github.com/sector-f/ssh-cli-forum/internal/service"
	"github.com/sector-f/ssh-cli-forum/internal/storage/sqlite"
	"go.uber.org/zap"
)

type authTestContext struct {
	ssh.Context
	username string
}

// The store runs its queries under this context, so the context.Context methods
// have to work. They behave like context.Background.
func (authTestContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (authTestContext) Done() <-chan struct{}       { return nil }
func (authTestContext) Err() error                  { return nil }
func (authTestContext) Value(any) any               { return nil }

func (c authTestContext) User() string        { return c.username }
func (authTestContext) SessionID() string     { return "test-session" }
func (authTestContext) ClientVersion() string { return "test-client" }
func (authTestContext) RemoteAddr() net.Addr  { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }

type authTestPublicKey struct {
	ssh.PublicKey
	key []byte
}

func (k authTestPublicKey) Marshal() []byte { return k.key }

func TestAuthHandlerAcceptsSignupAndMatchingKeysOnly(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "forum.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err := store.BootstrapAdmin(ctx, "alice", []byte("alice-key")); err != nil {
		t.Fatal(err)
	}
	handler := authHandler(zap.NewNop(), service.NewForum(store))

	tests := []struct {
		user string
		key  string
		want bool
	}{
		{service.SignupUsername, "any-key", true},
		{"alice", "alice-key", true},
		{"alice", "wrong-key", false},
		{"nobody", "alice-key", false},
	}
	for _, tc := range tests {
		got := handler(authTestContext{username: tc.user}, authTestPublicKey{key: []byte(tc.key)})
		if got != tc.want {
			t.Errorf("authHandler(%q, %q) = %t, want %t", tc.user, tc.key, got, tc.want)
		}
	}
}
