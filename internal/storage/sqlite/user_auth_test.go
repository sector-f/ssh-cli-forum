package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestAuthenticateUserRequiresKnownActiveAccount(t *testing.T) {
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
		want     bool
	}{
		{username: "active-member", role: service.RoleMember, status: service.StatusActive, want: true},
		{username: "active-admin", role: service.RoleAdmin, status: service.StatusActive, want: true},
		{username: "suspended", role: service.RoleMember, status: service.StatusSuspended},
		{username: "unknown-status", role: service.RoleMember, status: "pending"},
		{username: "unknown-role", role: "moderator", status: service.StatusActive},
	}

	for _, user := range users {
		code := "invite-" + user.username
		if _, err := store.db.ExecContext(ctx,
			"INSERT INTO invites (code, created_at, expires_at) VALUES (?, ?, ?)",
			code, nowText(), "9999-12-31T23:59:59Z"); err != nil {
			t.Fatal(err)
		}
		if _, err := store.db.ExecContext(ctx,
			"INSERT INTO users (username, pubkey, invite_code, role, status, created_at) VALUES (?, ?, ?, ?, ?, ?)",
			user.username, key, code, user.role, user.status, nowText()); err != nil {
			t.Fatalf("insert user %q: %v", user.username, err)
		}

		authenticated, err := store.AuthenticateUser(ctx, user.username, key)
		if err != nil {
			t.Fatalf("AuthenticateUser(%q) error = %v", user.username, err)
		}
		if authenticated != user.want {
			t.Errorf("AuthenticateUser(%q) = %t, want %t", user.username, authenticated, user.want)
		}

		var lastSeen sql.NullString
		if err := store.db.QueryRowContext(ctx,
			"SELECT last_seen_at FROM users WHERE username = ?", user.username).Scan(&lastSeen); err != nil {
			t.Fatal(err)
		}
		if user.want && !lastSeen.Valid {
			t.Errorf("successful authentication for %q did not update last_seen_at", user.username)
		}
		if !user.want && lastSeen.Valid {
			t.Errorf("rejected authentication for %q updated last_seen_at", user.username)
		}
	}
}
