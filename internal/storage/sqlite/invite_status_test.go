package sqlite

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// StatusAt (display) and CreateUser (enforcement) both derive from
// Invite.RedeemableAt (redeemed > revoked > expired). This test checks the store
// feeds them consistent data, and fails if they ever disagree about whether, and
// why, an invite is unusable.
func TestInviteStatusAgreesWithRegistration(t *testing.T) {
	ctx := context.Background()
	past := func() string { return time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano) }

	tests := []struct {
		name       string
		setup      func(t *testing.T, s *Store, code string)
		wantStatus string
		wantErr    error // from CreateUser; nil means registration succeeds
	}{
		{"available", func(t *testing.T, s *Store, code string) {
			mustNoErr(t, s.CreateInvite(ctx, code, time.Now().Add(time.Hour)))
		}, "available", nil},
		{"expired", func(t *testing.T, s *Store, code string) {
			mustNoErr(t, s.CreateInvite(ctx, code, time.Now().Add(-time.Hour)))
		}, "expired", service.ErrInviteExpired},
		{"revoked", func(t *testing.T, s *Store, code string) {
			mustNoErr(t, s.CreateInvite(ctx, code, time.Now().Add(time.Hour)))
			mustNoErr(t, s.RevokeInvite(ctx, code))
		}, "revoked", service.ErrInviteRevoked},
		{"revoked and expired", func(t *testing.T, s *Store, code string) {
			mustNoErr(t, s.CreateInvite(ctx, code, time.Now().Add(-time.Hour)))
			mustNoErr(t, s.RevokeInvite(ctx, code))
		}, "revoked", service.ErrInviteRevoked},
		{"redeemed", func(t *testing.T, s *Store, code string) {
			mustNoErr(t, s.CreateInvite(ctx, code, time.Now().Add(time.Hour)))
			mustNoErr(t, s.CreateUser(ctx, "redeemer", []byte{9}, code, service.RoleMember))
		}, "redeemed by redeemer", service.ErrInviteUsed},
		// RevokeInvite refuses redeemed invites, so force the state directly.
		{"redeemed then revoked", func(t *testing.T, s *Store, code string) {
			mustNoErr(t, s.CreateInvite(ctx, code, time.Now().Add(time.Hour)))
			mustNoErr(t, s.CreateUser(ctx, "redeemer", []byte{9}, code, service.RoleMember))
			if _, err := s.db.Exec("UPDATE invites SET revoked_at = ? WHERE code = ?", nowText(), code); err != nil {
				t.Fatal(err)
			}
		}, "redeemed by redeemer", service.ErrInviteUsed},
		{"redeemed then expired", func(t *testing.T, s *Store, code string) {
			mustNoErr(t, s.CreateInvite(ctx, code, time.Now().Add(time.Hour)))
			mustNoErr(t, s.CreateUser(ctx, "redeemer", []byte{9}, code, service.RoleMember))
			if _, err := s.db.Exec("UPDATE invites SET expires_at = ? WHERE code = ?", past(), code); err != nil {
				t.Fatal(err)
			}
		}, "redeemed by redeemer", service.ErrInviteUsed},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := openHandles(t, 1)[0]
			const code = "the-invite"
			tt.setup(t, s, code)

			invites, err := s.ListInvites(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var found *service.Invite
			for i := range invites {
				if invites[i].Code == code {
					found = &invites[i]
				}
			}
			if found == nil {
				t.Fatal("invite not listed")
			}
			if got := found.StatusAt(time.Now()); got != tt.wantStatus {
				t.Errorf("StatusAt = %q, want %q", got, tt.wantStatus)
			}

			err = s.CreateUser(ctx, "newcomer", []byte{7}, code, service.RoleMember)
			if tt.wantErr == nil && err != nil {
				t.Errorf("CreateUser err = %v, want success", err)
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Errorf("CreateUser err = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func mustNoErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
