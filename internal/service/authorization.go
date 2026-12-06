package service

// ValidateUserStatus validates a requested account status.
func ValidateUserStatus(status string) error {
	switch status {
	case StatusActive, StatusSuspended:
		return nil
	default:
		return ErrInvalidStatus
	}
}

// ValidateAccountAccess rejects accounts that must not be allowed to establish
// or continue an application session.
func ValidateAccountAccess(status string) error {
	if status == StatusSuspended {
		return ErrUserSuspended
	}
	return nil
}

// IsAdmin reports whether the user is an administrator.
func (u User) IsAdmin() bool { return u.Role == RoleAdmin }

// The policies below are fixed, not configurable permissions.

// CanManage reports whether user may manage the room: describe it and change its
// permissions. The owner and administrators may. The commons has no owner
// (OwnerID 0, real user ids start at 1), so only administrators manage it.
func (r WorldRoom) CanManage(user User) bool { return r.OwnerID == user.ID || user.IsAdmin() }

// CanManage reports whether user may change the board's permissions.
func (Board) CanManage(user User) bool { return user.IsAdmin() }

// CanManage reports whether user may change the topic's permissions.
func (Thread) CanManage(user User) bool { return user.IsAdmin() }

// CanDelete reports whether user may delete the topic: its author or an
// administrator.
func (t Thread) CanDelete(user User) bool { return user.IsAdmin() || user.ID == t.Author.ID }

// CanDelete reports whether user may delete the reply: its author or an
// administrator.
func (c Comment) CanDelete(user User) bool { return user.IsAdmin() || user.ID == c.Author.ID }
