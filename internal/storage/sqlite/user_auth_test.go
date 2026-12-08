package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestAuthenticateUserChecksOnlyTheKey(t *testing.T) {
	store := openTestStore(t) // alice, bob and admin all have the key {1}
	defer store.Close()
	ctx := context.Background()
	if err := store.SetUserStatus(ctx, "bob", service.StatusSuspended); err != nil {
		t.Fatal(err)
	}

	// The store doesn't apply account policy.
	user, ok, err := store.AuthenticateUser(ctx, "bob", []byte{1})
	if err != nil || !ok || user.Status != service.StatusSuspended {
		t.Errorf("a suspended member's key: ok=%t, status=%q, err=%v; want it accepted", ok, user.Status, err)
	}
	if _, ok, err := store.AuthenticateUser(ctx, "alice", nil); err != nil || ok {
		t.Errorf("an empty key: ok=%t, err=%v; want it refused", ok, err)
	}

	if _, _, err := store.AuthenticateUser(ctx, "alice", []byte{1}); err != nil {
		t.Fatal(err)
	}
	var lastSeen sql.NullInt64
	if err := store.db.QueryRowContext(ctx,
		"SELECT last_seen_at FROM users WHERE username = 'alice'").Scan(&lastSeen); err != nil {
		t.Fatal(err)
	}
	if lastSeen.Valid {
		t.Error("AuthenticateUser recorded alice as seen")
	}
}

func TestSetUserKeyReplacesTheKey(t *testing.T) {
	store := openTestStore(t) // alice, bob and admin all have the key {1}
	defer store.Close()
	ctx := context.Background()
	newKey := []byte{9, 9}

	if err := store.SetUserKey(ctx, "ALICE", newKey); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.AuthenticateUser(ctx, "alice", newKey); err != nil || !ok {
		t.Errorf("the new key was not accepted: ok=%t, err=%v", ok, err)
	}
	if _, ok, err := store.AuthenticateUser(ctx, "alice", []byte{1}); err != nil || ok {
		t.Errorf("the old key still works: ok=%t, err=%v", ok, err)
	}
	if _, ok, err := store.AuthenticateUser(ctx, "bob", []byte{1}); err != nil || !ok {
		t.Errorf("another member's key changed: ok=%t, err=%v", ok, err)
	}

	if err := store.SetUserKey(ctx, "nobody", newKey); !errors.Is(err, service.ErrUserNotFound) {
		t.Errorf("unknown member: error = %v, want %v", err, service.ErrUserNotFound)
	}
	if err := store.SetUserKey(ctx, "alice", nil); err == nil {
		t.Error("an empty key was accepted")
	}
	if _, ok, _ := store.AuthenticateUser(ctx, "alice", newKey); !ok {
		t.Error("a refused change replaced the key")
	}
}
