package service

import (
	"errors"
	"testing"
)

func TestValidateAccountAccess(t *testing.T) {
	tests := []struct {
		name   string
		role   string
		status string
		want   error
	}{
		{name: "active member", role: RoleMember, status: StatusActive},
		{name: "active administrator", role: RoleAdmin, status: StatusActive},
		{name: "suspended member", role: RoleMember, status: StatusSuspended, want: ErrUserSuspended},
		{name: "unknown status", role: RoleMember, status: "pending", want: ErrInvalidStatus},
		{name: "unknown role", role: "moderator", status: StatusActive, want: ErrInvalidRole},
		{name: "suspended status takes precedence", role: "moderator", status: StatusSuspended, want: ErrUserSuspended},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateAccountAccess(test.role, test.status)
			if !errors.Is(err, test.want) {
				t.Fatalf("ValidateAccountAccess(%q, %q) error = %v, want %v", test.role, test.status, err, test.want)
			}
		})
	}
}

func TestUserHasExplicitCapabilities(t *testing.T) {
	tests := []struct {
		name       string
		user       User
		capability Capability
		want       bool
	}{
		{name: "member capability for member", user: User{Role: RoleMember}, capability: CapabilityMember, want: true},
		{name: "member capability for admin", user: User{Role: RoleAdmin}, capability: CapabilityMember, want: true},
		{name: "admin capability for admin", user: User{Role: RoleAdmin}, capability: CapabilityAdmin, want: true},
		{name: "member cannot administer", user: User{Role: RoleMember}, capability: CapabilityAdmin},
		{name: "unknown role is denied", user: User{Role: "moderator"}, capability: CapabilityMember},
		{name: "unknown capability is denied", user: User{Role: RoleAdmin}, capability: Capability("root")},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.user.HasCapability(test.capability); got != test.want {
				t.Fatalf("HasCapability(%q) = %t, want %t", test.capability, got, test.want)
			}
		})
	}
}

func TestRequireRoomOwnerOrAdmin(t *testing.T) {
	room := WorldRoom{ID: 1, OwnerID: 10}
	tests := []struct {
		name string
		user User
		want error
	}{
		{name: "owner", user: User{ID: 10, Role: RoleMember}},
		{name: "administrator", user: User{ID: 20, Role: RoleAdmin}},
		{name: "other member", user: User{ID: 20, Role: RoleMember}, want: ErrPermissionDenied},
		{name: "unknown role", user: User{ID: 20, Role: "moderator"}, want: ErrPermissionDenied},
		{name: "unknown owner role", user: User{ID: 10, Role: "moderator"}, want: ErrPermissionDenied},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := requireRoomOwnerOrAdmin(test.user, room)
			if !errors.Is(err, test.want) {
				t.Fatalf("requireRoomOwnerOrAdmin() error = %v, want %v", err, test.want)
			}
		})
	}
}
