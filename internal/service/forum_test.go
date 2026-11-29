package service

import (
	"testing"
	"time"
)

func TestInviteStatusAt(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	future, past := now.Add(time.Hour), now.Add(-time.Hour)
	tests := []struct {
		name string
		inv  Invite
		want string
	}{
		{"available", Invite{ExpiresAt: future}, "available"},
		{"redeemed", Invite{ExpiresAt: future, RedeemedBy: "bob"}, "redeemed by bob"},
		{"revoked", Invite{ExpiresAt: future, RevokedAt: past}, "revoked"},
		{"expired", Invite{ExpiresAt: past}, "expired"},
		{"redeemed beats revoked", Invite{ExpiresAt: future, RedeemedBy: "bob", RevokedAt: past}, "redeemed by bob"},
		{"redeemed beats expired", Invite{ExpiresAt: past, RedeemedBy: "bob"}, "redeemed by bob"},
		{"revoked beats expired", Invite{ExpiresAt: past, RevokedAt: past}, "revoked"},
	}
	for _, tt := range tests {
		if got := tt.inv.StatusAt(now); got != tt.want {
			t.Errorf("%s: StatusAt = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestInviteRedeemableAt(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	future, past := now.Add(time.Hour), now.Add(-time.Hour)
	tests := []struct {
		name string
		inv  Invite
		want error
	}{
		{"available", Invite{ExpiresAt: future}, nil},
		{"redeemed", Invite{ExpiresAt: future, RedeemedBy: "bob"}, ErrInviteUsed},
		{"revoked", Invite{ExpiresAt: future, RevokedAt: past}, ErrInviteRevoked},
		{"expired", Invite{ExpiresAt: past}, ErrInviteExpired},
		{"redeemed beats revoked", Invite{ExpiresAt: future, RedeemedBy: "bob", RevokedAt: past}, ErrInviteUsed},
		{"redeemed beats expired", Invite{ExpiresAt: past, RedeemedBy: "bob"}, ErrInviteUsed},
		{"revoked beats expired", Invite{ExpiresAt: past, RevokedAt: past}, ErrInviteRevoked},
	}
	for _, tt := range tests {
		if got := tt.inv.RedeemableAt(now); got != tt.want {
			t.Errorf("%s: RedeemableAt = %v, want %v", tt.name, got, tt.want)
		}
	}
}
