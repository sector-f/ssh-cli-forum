package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestAuthenticateUserVerifiesKeyWithoutApplyingAccountPolicy(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	key := []byte{1, 2, 3}
	users := []struct {
		username string
		role     string
		status   string
	}{
		{username: "active-member", role: service.RoleMember, status: service.StatusActive},
		{username: "active-admin", role: service.RoleAdmin, status: service.StatusActive},
		{username: "suspended", role: service.RoleMember, status: service.StatusSuspended},
		{username: "unknown-status", role: service.RoleMember, status: "pending"},
		{username: "unknown-role", role: "moderator", status: service.StatusActive},
	}

	var activeUser service.User
	for _, tc := range users {
		code := "invite-" + tc.username
		if _, err := store.db.ExecContext(ctx,
			"INSERT INTO invites (code, created_at, expires_at) VALUES (?, ?, ?)",
			code, nowText(), "9999-12-31T23:59:59Z"); err != nil {
			t.Fatal(err)
		}
		if _, err := store.db.ExecContext(ctx,
			"INSERT INTO users (username, pubkey, invite_code, role, status, created_at) VALUES (?, ?, ?, ?, ?, ?)",
			tc.username, key, code, tc.role, tc.status, nowText()); err != nil {
			t.Fatalf("insert user %q: %v", tc.username, err)
		}

		user, authenticated, err := store.AuthenticateUser(ctx, tc.username, key)
		if err != nil {
			t.Fatalf("AuthenticateUser(%q) error = %v", tc.username, err)
		}
		if !authenticated {
			t.Errorf("AuthenticateUser(%q) did not recognize the matching key", tc.username)
			continue
		}
		if user.Username != tc.username || user.Role != tc.role || user.Status != tc.status {
			t.Errorf("AuthenticateUser(%q) returned account %#v", tc.username, user)
		}
		if !user.LastSeenAt.IsZero() {
			t.Errorf("AuthenticateUser(%q) unexpectedly updated LastSeenAt: %v", tc.username, user.LastSeenAt)
		}

		var lastSeen sql.NullString
		if err := store.db.QueryRowContext(ctx,
			"SELECT last_seen_at FROM users WHERE username = ?", tc.username).Scan(&lastSeen); err != nil {
			t.Fatal(err)
		}
		if lastSeen.Valid {
			t.Errorf("AuthenticateUser(%q) unexpectedly persisted last_seen_at", tc.username)
		}
		if tc.username == "active-member" {
			activeUser = user
		}
	}

	if _, authenticated, err := store.AuthenticateUser(ctx, "active-member", []byte("wrong key")); err != nil {
		t.Fatalf("AuthenticateUser with wrong key error = %v", err)
	} else if authenticated {
		t.Error("AuthenticateUser accepted a mismatched key")
	}
	if _, authenticated, err := store.AuthenticateUser(ctx, "does-not-exist", key); err != nil {
		t.Fatalf("AuthenticateUser with unknown username error = %v", err)
	} else if authenticated {
		t.Error("AuthenticateUser accepted an unknown username")
	}
	if _, authenticated, err := store.AuthenticateUser(ctx, "active-member", nil); err != nil {
		t.Fatalf("AuthenticateUser with empty key error = %v", err)
	} else if authenticated {
		t.Error("AuthenticateUser accepted an empty key")
	}

	if err := store.UpdateLastSeen(ctx, activeUser.ID); err != nil {
		t.Fatalf("UpdateLastSeen: %v", err)
	}
	var lastSeen sql.NullString
	if err := store.db.QueryRowContext(ctx,
		"SELECT last_seen_at FROM users WHERE username = ?", activeUser.Username).Scan(&lastSeen); err != nil {
		t.Fatal(err)
	}
	if !lastSeen.Valid {
		t.Error("UpdateLastSeen did not persist last_seen_at")
	}
	if err := store.UpdateLastSeen(ctx, -1); !errors.Is(err, service.ErrUserNotFound) {
		t.Errorf("UpdateLastSeen for unknown user error = %v, want %v", err, service.ErrUserNotFound)
	}
}
