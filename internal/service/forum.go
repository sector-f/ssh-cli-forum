package service

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Forum is the application. It holds the store and the live state that the
// whole process shares.
type Forum struct {
	store Store
	hub   *Hub
	// admission makes "check a room's enter rule, then change who is inside"
	// atomic. JoinRoom holds it from reading the rule until it has joined the
	// hub, and SetRoomPermission holds it from writing the rule until it has
	// evicted everyone the rule shuts out. Without admission, a join that read
	// the old rule could complete just after an eviction and leave someone
	// inside a room they may not enter. Callers hold admission across SQLite
	// calls, which is acceptable at this scale.
	// Take admission before the hub's lock, and never while holding the hub's
	// lock.
	admission sync.Mutex

	connections connections
}

func NewForum(store Store) *Forum {
	return &Forum{store: store, hub: NewHub(), connections: connections{byUser: make(map[int]map[*Connection]struct{})}}
}

// Authenticate checks a login's key. It returns ErrPermissionDenied for both an
// unknown user and a wrong key, so the caller cannot tell which one failed, and
// it returns ErrUserSuspended for a suspended account.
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

// RecordSeen stores the member's last-seen time and returns the time it
// replaced, or the zero time if the member was never seen before. The caller
// logs any failure and continues, because a failure here must never lock a
// member out.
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
	// The store checks the invite in the same transaction as the insert.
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
