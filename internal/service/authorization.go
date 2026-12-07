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

// CanManage reports whether user may manage the room, which means describing it
// and changing its permissions. The owner and administrators may manage a room.
// The chat room has no owner (its OwnerID is 0, and real user IDs start at 1),
// so only administrators can manage it.
func (r Room) CanManage(user User) bool { return r.OwnerID == user.ID || user.IsAdmin() }

// CanManage reports whether user may change the board's permissions.
func (Board) CanManage(user User) bool { return user.IsAdmin() }

// CanManage reports whether user may change the thread's permissions.
func (Thread) CanManage(user User) bool { return user.IsAdmin() }

// CanDelete reports whether user may delete the thread. Only the thread's
// author and administrators may delete it.
func (t Thread) CanDelete(user User) bool { return user.IsAdmin() || user.ID == t.Author.ID }

// CanDelete reports whether user may delete the reply. Only the reply's author
// and administrators may delete it.
func (c Reply) CanDelete(user User) bool { return user.IsAdmin() || user.ID == c.Author.ID }
