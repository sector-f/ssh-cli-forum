package service

// Capability is an explicit action a user may perform. Capabilities are not
// ordered: callers must ask for the specific capability they need.
type Capability string

const (
	CapabilityMember Capability = "member"
	CapabilityAdmin  Capability = "admin"
)

// HasCapability reports whether the user's recognized role grants capability.
// Unknown roles and unknown capabilities are denied.
func (u User) HasCapability(capability Capability) bool {
	switch capability {
	case CapabilityMember:
		return u.Role == RoleMember || u.Role == RoleAdmin
	case CapabilityAdmin:
		return u.Role == RoleAdmin
	default:
		return false
	}
}

// ValidateAccountAccess rejects accounts that must not be allowed to establish
// or continue an application session. Unknown persisted states fail closed.
func ValidateAccountAccess(role, status string) error {
	switch status {
	case StatusActive:
	case StatusSuspended:
		return ErrUserSuspended
	default:
		return ErrInvalidStatus
	}

	switch role {
	case RoleMember, RoleAdmin:
		return nil
	default:
		return ErrInvalidRole
	}
}

// requireRoomOwnerOrAdmin centralizes the authorization rule for managing a
// room. Administrative access is granted only by the explicit admin capability.
func requireRoomOwnerOrAdmin(user User, room WorldRoom) error {
	if room.OwnerID == user.ID || user.HasCapability(CapabilityAdmin) {
		return nil
	}
	return ErrPermissionDenied
}
