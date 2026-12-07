package service

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Forum is the application: the store plus process-wide live state.
type Forum struct {
	store Store
	hub   *Hub
	// admission makes "check a room's enter rule, then change who is inside"
	// atomic. JoinRoom holds it from reading the rule through joining the hub;
	// SetRoomPermission holds it from writing the rule through evicting. Without
	// it a join that read the old rule could land just after an eviction and
	// leave someone inside a room they may not enter. It is held across SQLite
	// calls; that is fine at this size.
	// Take it before the hub's lock, never while holding it.
	admission sync.Mutex

	connections connections
}

func NewForum(store Store) *Forum {
	return &Forum{store: store, hub: NewHub(), connections: connections{byUser: make(map[int]map[*Connection]struct{})}}
}

// Authenticate checks a login's key. An unknown user or a wrong key is
// ErrPermissionDenied, so the caller cannot tell which; a suspended account is
// ErrUserSuspended.
func (f *Forum) Authenticate(ctx context.Context, username string, key []byte) (User, error) {
	user, ok, err := f.store.AuthenticateUser(ctx, username, key)
	if err != nil {
		return User{}, err
	}
	if !ok {
		return User{}, ErrPermissionDenied
	}
	if err := ValidateAccountAccess(user.Status); err != nil {
		return User{}, err
	}
	return user, nil
}

// RecordSeen stores the member's last-seen time and returns the one it replaced;
// the zero time means never. The caller logs a failure and carries on: it must
// never lock a member out.
func (f *Forum) RecordSeen(ctx context.Context, userID int) (previous time.Time, err error) {
	return f.store.UpdateLastSeen(ctx, userID)
}

// Register creates a member account against an invitation.
func (f *Forum) Register(ctx context.Context, username string, key []byte, inviteCode string) error {
	if err := ValidateUsername(username); err != nil {
		return err
	}
	if len(key) == 0 {
		return ErrUsernameInvalid
	}
	// Invite validity is enforced by the store in the same transaction as the
	// insert.
	return f.store.CreateUser(ctx, username, key, inviteCode, RoleMember)
}

// BootstrapAdmin creates the first administrator. The store rejects the call
// with ErrAdminExists if any administrator exists.
func (f *Forum) BootstrapAdmin(ctx context.Context, username string, key []byte) error {
	if err := ValidateUsername(username); err != nil {
		return err
	}
	if len(key) == 0 {
		return ErrUsernameInvalid
	}
	return f.store.BootstrapAdmin(ctx, username, key)
}

// SetUserKey replaces a member's SSH public key. Like BootstrapAdmin it acts
// without a session, for the operator who runs forumctl.
func (f *Forum) SetUserKey(ctx context.Context, username string, key []byte) error {
	return f.store.SetUserKey(ctx, username, key)
}

// SessionFor returns the session of an already-authenticated member, looked up
// by username. It refuses a suspended account.
func (f *Forum) SessionFor(ctx context.Context, username string) (*Session, error) {
	user, err := f.store.GetUserByUsername(ctx, username)
	if err != nil {
		return nil, fmt.Errorf("load account: %w", err)
	}
	if err := ValidateAccountAccess(user.Status); err != nil {
		return nil, err
	}
	return f.Session(user.ID), nil
}

// Session returns one connection's view of the forum, acting as the given user.
func (f *Forum) Session(actorID int) *Session {
	return &Session{forum: f, actorID: actorID}
}
