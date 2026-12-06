package service

import (
	"context"
	"fmt"
)

// ActorLoader loads an account by its ID. Both the persistence UserService and
// the session-facing UserSession satisfy it, so ResolveActor can serve every
// session type without depending on a particular one.
type ActorLoader interface {
	GetUserByID(ctx context.Context, id int) (User, error)
}

// ResolveActor is the single definition of "load the acting user and confirm the
// account may act in a session." The session facades and the terminal's
// per-input capability refresh all go through it, so the policy for who may act
// lives in exactly one place. A nil loader or a non-positive actorID is treated
// as an unauthenticated caller.
func ResolveActor(ctx context.Context, users ActorLoader, actorID int) (User, error) {
	if users == nil || actorID <= 0 {
		return User{}, ErrPermissionDenied
	}
	user, err := users.GetUserByID(ctx, actorID)
	if err != nil {
		return User{}, fmt.Errorf("load acting user: %w", err)
	}
	if err := ValidateAccountAccess(user.Role, user.Status); err != nil {
		return User{}, err
	}
	return user, nil
}

// Capability is an explicit action a user may perform. Capabilities are not
// ordered: callers must ask for the specific capability they need.
type Capability string

const CapabilityAdmin Capability = "admin"

// HasCapability reports whether the user's recognized role grants capability.
// Capabilities name powers above the baseline that every recognized account
// already has, so there is deliberately no "member" capability. Unknown roles
// and unknown capabilities are denied.
func (u User) HasCapability(capability Capability) bool {
	switch capability {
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

// CanManage reports whether user may manage the room: describe it and change its
// permissions. A recognized account may manage a room it owns, and the admin
// capability may manage any room. An unknown or cleared role is denied. The
// commons has no owner (OwnerID 0, real user ids start at 1), so only
// administrators manage it.
func (r WorldRoom) CanManage(user User) error {
	if ValidateUserRole(user.Role) != nil {
		return ErrPermissionDenied
	}
	if r.OwnerID == user.ID || user.HasCapability(CapabilityAdmin) {
		return nil
	}
	return ErrPermissionDenied
}

// requireCanPlaceItem allows anyone in an open room; otherwise the room's owner
// or an administrator.
func requireCanPlaceItem(user User, room WorldRoom) error {
	if room.Open && ValidateUserRole(user.Role) == nil {
		return nil
	}
	if room.CanManage(user) != nil {
		return ErrRoomClosed
	}
	return nil
}

// requireCanRemoveItem allows the item's creator, the room's owner, or an administrator.
func requireCanRemoveItem(user User, room WorldRoom, item WorldItem) error {
	if item.CreatorID == user.ID {
		return nil
	}
	return room.CanManage(user)
}

// Deletion is fixed policy, not a configurable Permission: the author or an
// administrator.
func canDelete(user User, author User) error {
	if user.HasCapability(CapabilityAdmin) || user.ID == author.ID {
		return nil
	}
	return ErrPermissionDenied
}

// CanDelete reports whether user may delete the topic.
func (t Thread) CanDelete(user User) error { return canDelete(user, t.Author) }

// CanDelete reports whether user may delete the reply.
func (c Comment) CanDelete(user User) error { return canDelete(user, c.Author) }

// The manage right — who may change an object's permissions — is fixed policy
// too. For boards and topics it is administrators only.
func requireAdminUser(user User) error {
	if user.HasCapability(CapabilityAdmin) {
		return nil
	}
	return ErrPermissionDenied
}

// CanManage reports whether user may change the board's permissions.
func (Board) CanManage(user User) error { return requireAdminUser(user) }

// CanManage reports whether user may change the topic's permissions.
func (Thread) CanManage(user User) error { return requireAdminUser(user) }
