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
		{"revoked beats redeemed", Invite{ExpiresAt: future, RedeemedBy: "bob", RevokedAt: past}, "revoked"},
		{"expired beats redeemed", Invite{ExpiresAt: past, RedeemedBy: "bob"}, "expired"},
		{"revoked beats expired", Invite{ExpiresAt: past, RevokedAt: past}, "revoked"},
	}
	for _, tt := range tests {
		if got := tt.inv.StatusAt(now); got != tt.want {
			t.Errorf("%s: StatusAt = %q, want %q", tt.name, got, tt.want)
		}
	}
}
