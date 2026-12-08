package service

import (
	"testing"
	"time"
)

func TestInviteStatusAndRedeemability(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	future, past := now.Add(time.Hour), now.Add(-time.Hour)
	tests := []struct {
		name       string
		inv        Invite
		wantStatus string
		wantErr    error
	}{
		{"available", Invite{ExpiresAt: future}, "available", nil},
		{"redeemed", Invite{ExpiresAt: future, RedeemedBy: "bob"}, "redeemed by bob", ErrInviteUsed},
		{"revoked", Invite{ExpiresAt: future, RevokedAt: past}, "revoked", ErrInviteRevoked},
		{"expired", Invite{ExpiresAt: past}, "expired", ErrInviteExpired},
		{"redeemed beats revoked", Invite{ExpiresAt: future, RedeemedBy: "bob", RevokedAt: past}, "redeemed by bob", ErrInviteUsed},
		{"redeemed beats expired", Invite{ExpiresAt: past, RedeemedBy: "bob"}, "redeemed by bob", ErrInviteUsed},
		{"revoked beats expired", Invite{ExpiresAt: past, RevokedAt: past}, "revoked", ErrInviteRevoked},
	}
	for _, tt := range tests {
		if got := tt.inv.StatusAt(now); got != tt.wantStatus {
			t.Errorf("%s: StatusAt = %q, want %q", tt.name, got, tt.wantStatus)
		}
		if got := tt.inv.RedeemableAt(now); got != tt.wantErr {
			t.Errorf("%s: RedeemableAt = %v, want %v", tt.name, got, tt.wantErr)
		}
	}
}
