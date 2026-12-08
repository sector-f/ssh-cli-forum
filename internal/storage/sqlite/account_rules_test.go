package sqlite

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// seedUser inserts an account (with its own invite) directly, bypassing the
// service rules so tests can build any starting state.
func seedUser(t *testing.T, s *Store, name, role, status string) {
	t.Helper()
	code := "seed-" + name
	if _, err := s.db.Exec("INSERT INTO invites(code, created_at, expires_at) VALUES(?, ?, ?)",
		code, now(), farFuture.Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO users(username, pubkey, invite_code, role, status, created_at)
		VALUES(?, ?, ?, ?, ?, ?)`, name, []byte(name), code, role, status, now()); err != nil {
		t.Fatal(err)
	}
}

func TestBootstrapAdminRules(t *testing.T) {
	ctx := context.Background()

	t.Run("empty database", func(t *testing.T) {
		s := openHandles(t, 1)[0]
		if err := s.BootstrapAdmin(ctx, "alice", []byte{1}); err != nil {
			t.Fatal(err)
		}
		u, err := s.GetUserByUsername(ctx, "alice")
		if err != nil || u.Role != service.RoleAdmin {
			t.Fatalf("user = %+v, err = %v, want an admin", u, err)
		}
	})

	t.Run("admin already exists", func(t *testing.T) {
		s := openHandles(t, 1)[0]
		seedUser(t, s, "alice", service.RoleAdmin, service.StatusActive)
		if err := s.BootstrapAdmin(ctx, "bob", []byte{2}); !errors.Is(err, service.ErrAdminExists) {
			t.Fatalf("err = %v, want ErrAdminExists", err)
		}
	})

	// This test pins the current behaviour. A suspended administrator still
	// counts as "an administrator exists", which matches User.IsAdmin because
	// IsAdmin checks only the role.
	t.Run("only a suspended admin exists", func(t *testing.T) {
		s := openHandles(t, 1)[0]
		seedUser(t, s, "alice", service.RoleAdmin, service.StatusSuspended)
		if err := s.BootstrapAdmin(ctx, "bob", []byte{2}); !errors.Is(err, service.ErrAdminExists) {
			t.Fatalf("err = %v, want ErrAdminExists", err)
		}
	})

	t.Run("members do not block bootstrap", func(t *testing.T) {
		s := openHandles(t, 1)[0]
		seedUser(t, s, "carol", service.RoleMember, service.StatusActive)
		if err := s.BootstrapAdmin(ctx, "alice", []byte{1}); err != nil {
			t.Fatalf("err = %v, want success", err)
		}
	})
}

func TestSetUserStatusRules(t *testing.T) {
	type seed struct{ name, role, status string }
	active, suspended := service.StatusActive, service.StatusSuspended
	admin, member := service.RoleAdmin, service.RoleMember

	tests := []struct {
		name       string
		seeds      []seed
		target     string
		status     string
		wantErr    error
		wantStatus string // target's status afterwards, or "" to skip the check
	}{
		{"suspend the sole active admin",
			[]seed{{"alice", admin, active}}, "alice", suspended, service.ErrLastAdmin, active},
		{"suspend one of two active admins",
			[]seed{{"alice", admin, active}, {"bob", admin, active}}, "alice", suspended, nil, suspended},
		{"suspend a member while one admin exists",
			[]seed{{"alice", admin, active}, {"carol", member, active}}, "carol", suspended, nil, suspended},
		{"re-suspend an already suspended admin while another admin is active",
			[]seed{{"alice", admin, active}, {"bob", admin, suspended}}, "bob", suspended, nil, suspended},
		{"suspend the only active admin when the other admin is suspended",
			[]seed{{"alice", admin, active}, {"bob", admin, suspended}}, "alice", suspended, service.ErrLastAdmin, active},
		{"reactivate a suspended admin",
			[]seed{{"alice", admin, active}, {"bob", admin, suspended}}, "bob", active, nil, active},
		{"unknown user",
			[]seed{{"alice", admin, active}}, "ghost", suspended, service.ErrUserNotFound, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := openHandles(t, 1)[0]
			for _, sd := range tt.seeds {
				seedUser(t, s, sd.name, sd.role, sd.status)
			}
			err := s.SetUserStatus(context.Background(), tt.target, tt.status)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantStatus == "" {
				return
			}
			u, err := s.GetUserByUsername(context.Background(), tt.target)
			if err != nil || u.Status != tt.wantStatus {
				t.Fatalf("status = %q (err %v), want %q", u.Status, err, tt.wantStatus)
			}
		})
	}
}

func TestCreateUserRules(t *testing.T) {
	ctx := context.Background()
	s := openHandles(t, 1)[0]
	future := time.Now().Add(time.Hour)
	for _, code := range []string{"one", "two", "three"} {
		if err := s.CreateInvite(ctx, code, future); err != nil {
			t.Fatal(err)
		}
	}

	if err := s.CreateUser(ctx, "alice", []byte{1}, "one", service.RoleMember); err != nil {
		t.Fatal(err)
	}

	// A redeemed invite cannot be reused, even by a different username.
	if err := s.CreateUser(ctx, "bob", []byte{2}, "one", service.RoleMember); !errors.Is(err, service.ErrInviteUsed) {
		t.Fatalf("reused invite: err = %v, want ErrInviteUsed", err)
	}

	// A taken username (compared case-insensitively) is rejected...
	if err := s.CreateUser(ctx, "ALICE", []byte{3}, "two", service.RoleMember); !errors.Is(err, service.ErrUserExists) {
		t.Fatalf("taken username: err = %v, want ErrUserExists", err)
	}
	// ...and the failed attempt must not have consumed the invite.
	if err := s.CreateUser(ctx, "carol", []byte{4}, "two", service.RoleMember); err != nil {
		t.Fatalf("invite consumed by a failed registration: %v", err)
	}

	if err := s.CreateUser(ctx, "dave", []byte{5}, "missing", service.RoleMember); !errors.Is(err, service.ErrInviteInvalid) {
		t.Fatalf("unknown invite: err = %v, want ErrInviteInvalid", err)
	}
}

func TestRevokeInviteRules(t *testing.T) {
	ctx := context.Background()
	s := openHandles(t, 1)[0]
	future := time.Now().Add(time.Hour)
	for _, code := range []string{"fresh", "used"} {
		if err := s.CreateInvite(ctx, code, future); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.CreateUser(ctx, "alice", []byte{1}, "used", service.RoleMember); err != nil {
		t.Fatal(err)
	}

	if err := s.RevokeInvite(ctx, "used"); !errors.Is(err, service.ErrInviteRedeemed) {
		t.Fatalf("revoke redeemed: err = %v, want ErrInviteRedeemed", err)
	}
	if err := s.RevokeInvite(ctx, "missing"); !errors.Is(err, service.ErrInviteInvalid) {
		t.Fatalf("revoke unknown: err = %v, want ErrInviteInvalid", err)
	}
	if err := s.RevokeInvite(ctx, "fresh"); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeInvite(ctx, "fresh"); err != nil {
		t.Fatalf("revoking twice: err = %v, want no-op", err)
	}

	invites, err := s.ListInvites(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, inv := range invites {
		switch inv.Code {
		case "used":
			if !inv.RevokedAt.IsZero() || inv.RedeemedBy != "alice" {
				t.Errorf("redeemed invite was modified: %+v", inv)
			}
		case "fresh":
			if inv.RevokedAt.IsZero() {
				t.Errorf("fresh invite not revoked: %+v", inv)
			}
		}
	}
}
