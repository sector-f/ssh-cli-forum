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

// ValidateUserStatus validates a persisted or requested account status.
func ValidateUserStatus(status string) error {
	switch status {
	case StatusActive, StatusSuspended:
		return nil
	default:
		return ErrInvalidStatus
	}
}

// ValidateUserRole rejects roles that have no defined capability mapping.
func ValidateUserRole(role string) error {
	switch role {
	case RoleMember, RoleAdmin:
		return nil
	default:
		return ErrInvalidRole
	}
}

// ValidateAccountAccess rejects accounts that must not be allowed to establish
// or continue an application session. Unknown persisted states fail closed.
func ValidateAccountAccess(role, status string) error {
	if err := ValidateUserStatus(status); err != nil {
		return err
	}
	if status == StatusSuspended {
		return ErrUserSuspended
	}
	return ValidateUserRole(role)
}

// requireRoomOwnerOrAdmin centralizes the authorization rule for managing a
// room. Administrative access is granted only by the explicit admin capability.
func requireRoomOwnerOrAdmin(user User, room WorldRoom) error {
	if !user.HasCapability(CapabilityMember) {
		return ErrPermissionDenied
	}
	if room.OwnerID == user.ID || user.HasCapability(CapabilityAdmin) {
		return nil
	}
	return ErrPermissionDenied
}
