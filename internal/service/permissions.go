package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

var ErrUnknownPermission = errors.New("unknown permission")

// Audience is a rule's stance before its exceptions apply.
type Audience int

const (
	AudienceEveryone Audience = iota // any active member
	AudienceNobody                   // closed: only admins and a type's privileged party pass
)

// Rule says who an action is open to, besides admins and a type's privileged
// party. The zero value is {AudienceEveryone, nil}, which is what a missing row
// means: an object with no stored rule is open.
//
//	everyone                -> {AudienceEveryone, nil}
//	nobody                  -> {AudienceNobody,   nil}
//	only alice,bob          -> {AudienceNobody,   [alice,bob]}   // nobody-except
//	everyone-except spammer -> {AudienceEveryone, [spammer]}
type Rule struct {
	Base       Audience
	Exceptions []int // user IDs that flip the base
}

// Allows reports whether userID satisfies the rule on its own.
func (r Rule) Allows(userID int) bool {
	excepted := slices.Contains(r.Exceptions, userID)
	if r.Base == AudienceEveryone {
		return !excepted
	}
	return excepted // nobody, except these
}

// Permission names one configurable permission. ObjectType and Key are what is
// stored in permission_rules (the object type is a stable string, deliberately
// decoupled from the Go type name so a rename never orphans stored rows); Key is
// also the word typed after `access`.
type Permission struct {
	ObjectType string
	Key        string
	Label      string
}

var (
	RoomEnter  = Permission{"room", "enter", "Who may enter this room"}
	RoomPlace  = Permission{"room", "place", "Who may place items here"}
	BoardPost  = Permission{"board", "post", "Who may post here"}
	ThreadPost = Permission{"thread", "post", "Who may post in this thread"}
)

// What `access` lists for each type.
func (WorldRoom) Permissions() []Permission { return []Permission{RoomEnter, RoomPlace} }
func (Board) Permissions() []Permission     { return []Permission{BoardPost} }
func (Thread) Permissions() []Permission    { return []Permission{ThreadPost} }

// PermissionSetting is the resolved form of one rule that the terminal sees:
// usernames, never user IDs.
type PermissionSetting struct {
	// Key identifies which permission this is; it matches the Permission's Key.
	Key string
	// Label is the human-readable description shown when listing permissions.
	Label string
	// Base is the rule's default stance before exceptions are applied.
	Base Audience
	// Except names the members who flip the base stance, by username.
	Except []string
}

// check is the one decision: admins pass, a privileged party passes, otherwise
// the stored rule decides, and deny is returned if it refuses. It loads the rule
// itself, so it can't be skipped.
func (s *Session) check(ctx context.Context, p Permission, objectID int, user User, privileged bool, deny error) error {
	if user.IsAdmin() || privileged {
		return nil
	}
	rule, err := s.forum.store.Rule(ctx, p.ObjectType, objectID, p.Key)
	if err != nil {
		return err
	}
	if rule.Allows(user.ID) {
		return nil
	}
	return deny
}

// The only callers of check: one wrapper per permission.

// canEnter reports whether user may step into the room. The commons has no owner
// (OwnerID 0), which no real user has.
func (s *Session) canEnter(ctx context.Context, user User, room WorldRoom) error {
	return s.check(ctx, RoomEnter, room.ID, user, user.ID == room.OwnerID, ErrRoomEntryDenied)
}

// canPlace reports whether user may place an item in the room.
func (s *Session) canPlace(ctx context.Context, user User, room WorldRoom) error {
	return s.check(ctx, RoomPlace, room.ID, user, user.ID == room.OwnerID, ErrRoomClosed)
}

// canPost reports whether user may post in the board. An archived board accepts
// nothing, from administrators too; a closed board is administrators-only.
func (s *Session) canPost(ctx context.Context, user User, board Board) error {
	if board.Status == BoardArchived {
		return ErrBoardArchived
	}
	return s.check(ctx, BoardPost, board.ID, user, false, ErrBoardClosed)
}

// canReply reports whether user may reply in the thread: the board's rule
// applies as well as the thread's own.
func (s *Session) canReply(ctx context.Context, user User, thread Thread) error {
	board, err := s.forum.store.GetBoardByID(ctx, thread.BoardID)
	if err != nil {
		return err
	}
	if err := s.canPost(ctx, user, board); err != nil {
		return err
	}
	return s.check(ctx, ThreadPost, thread.ID, user, false, ErrThreadLocked)
}

// settings resolves each permission's current rule into the form the terminal
// shows.
func (s *Session) settings(ctx context.Context, perms []Permission, objectID int) ([]PermissionSetting, error) {
	settings := make([]PermissionSetting, 0, len(perms))
	for _, p := range perms {
		rule, err := s.forum.store.Rule(ctx, p.ObjectType, objectID, p.Key)
		if err != nil {
			return nil, err
		}
		setting := PermissionSetting{Key: p.Key, Label: p.Label, Base: rule.Base}
		for _, id := range rule.Exceptions {
			user, err := s.forum.store.GetUserByID(ctx, id)
			if err != nil {
				return nil, err
			}
			setting.Except = append(setting.Except, user.Username)
		}
		slices.Sort(setting.Except)
		settings = append(settings, setting)
	}
	return settings, nil
}

// setRule stores a new rule for one permission of an object, after checking that
// the type has that permission and that every named user exists. The caller must
// already have checked the actor's manage right.
func (s *Session) setRule(ctx context.Context, perms []Permission, objectID int, key string, base Audience, except []string) error {
	i := slices.IndexFunc(perms, func(p Permission) bool { return p.Key == key })
	if i < 0 {
		keys := make([]string, len(perms))
		for j, p := range perms {
			keys[j] = p.Key
		}
		return fmt.Errorf("%w %q (expected: %s)", ErrUnknownPermission, key, strings.Join(keys, ", "))
	}
	rule := Rule{Base: base}
	for _, name := range except {
		user, err := s.forum.store.GetUserByUsername(ctx, name)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		rule.Exceptions = append(rule.Exceptions, user.ID)
	}
	return s.forum.store.SetRule(ctx, perms[i].ObjectType, objectID, key, rule)
}

// RoomPermissions lists a room's permissions and their current rules. Any
// active member may read them; changing them needs the manage right.
func (s *Session) RoomPermissions(ctx context.Context, roomID int) ([]PermissionSetting, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	room, err := s.forum.store.GetWorldRoomByID(ctx, roomID)
	if err != nil {
		return nil, err
	}
	return s.settings(ctx, room.Permissions(), roomID)
}

// SetRoomPermission changes one of a room's rules.
func (s *Session) SetRoomPermission(ctx context.Context, roomID int, key string, base Audience, except []string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	room, err := s.forum.store.GetWorldRoomByID(ctx, roomID)
	if err != nil {
		return err
	}
	if !room.CanManage(user) {
		return ErrPermissionDenied
	}
	s.forum.admission.Lock()
	defer s.forum.admission.Unlock()
	if err := s.setRule(ctx, room.Permissions(), roomID, key, base, except); err != nil {
		return err
	}
	// Presence must stay honest: anyone inside who the new rule keeps out is
	// removed, which ends their subscription so they stop hearing the room and
	// can no longer say anything in it. Owners and administrators always pass
	// canEnter, so they are never evicted. Only the enter rule can evict (place
	// leaves canEnter unchanged), so this runs after every rule change. It all
	// runs under admission, which keeps a concurrent JoinRoom from slipping in
	// after the occupant snapshot.
	var evict []int
	for _, occupant := range s.forum.hub.Occupants(roomID) {
		occupantUser, err := s.forum.store.GetUserByID(ctx, occupant.UserID)
		if err != nil {
			return err
		}
		if s.canEnter(ctx, occupantUser, room) != nil {
			evict = append(evict, occupant.UserID)
		}
	}
	s.forum.hub.EvictUsers(roomID, evict)
	return nil
}

// BoardPermissions lists a board's permissions and their current rules. Any
// active member may read them; changing them needs the manage right.
func (s *Session) BoardPermissions(ctx context.Context, boardID int) ([]PermissionSetting, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	board, err := s.forum.store.GetBoardByID(ctx, boardID)
	if err != nil {
		return nil, err
	}
	return s.settings(ctx, board.Permissions(), boardID)
}

// SetBoardPermission changes one of a board's rules.
func (s *Session) SetBoardPermission(ctx context.Context, boardID int, key string, base Audience, except []string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	board, err := s.forum.store.GetBoardByID(ctx, boardID)
	if err != nil {
		return err
	}
	if !board.CanManage(user) {
		return ErrPermissionDenied
	}
	return s.setRule(ctx, board.Permissions(), boardID, key, base, except)
}

// ThreadPermissions lists a thread's permissions and their current rules.
func (s *Session) ThreadPermissions(ctx context.Context, threadID int) ([]PermissionSetting, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	thread, err := s.forum.store.GetThreadByID(ctx, threadID)
	if err != nil {
		return nil, err
	}
	return s.settings(ctx, thread.Permissions(), threadID)
}

// SetThreadPermission changes one of a thread's rules.
func (s *Session) SetThreadPermission(ctx context.Context, threadID int, key string, base Audience, except []string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	thread, err := s.forum.store.GetThreadByID(ctx, threadID)
	if err != nil {
		return err
	}
	if !thread.CanManage(user) {
		return ErrPermissionDenied
	}
	return s.setRule(ctx, thread.Permissions(), threadID, key, base, except)
}
