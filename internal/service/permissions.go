package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

var ErrUnknownPermission = errors.New("unknown permission")

// DefaultAudience is a rule's stance before its exceptions apply.
type DefaultAudience int

const (
	AudienceEveryone DefaultAudience = iota // any active member
	AudienceNobody                          // closed: only privileged users pass
)

// AudienceRule names who — besides the admins and any privileged party a type
// recognises — an action is open to. The zero value is {AudienceEveryone, nil},
// so an object with no stored rule is open by default and no migration has to
// backfill existing rows.
//
//	everyone                -> {AudienceEveryone, nil}
//	nobody                  -> {AudienceNobody,   nil}
//	only alice,bob          -> {AudienceNobody,   [alice,bob]}   // nobody-except
//	everyone-except spammer -> {AudienceEveryone, [spammer]}
type AudienceRule struct {
	Base       DefaultAudience
	Exceptions []int // user IDs that flip the base
}

// Allows reports whether userID satisfies the rule on its own — the base case the
// decision falls back to after admin and any privileged party.
func (r AudienceRule) Allows(userID int) bool {
	excepted := false
	for _, id := range r.Exceptions {
		if id == userID {
			excepted = true
			break
		}
	}
	if r.Base == AudienceEveryone {
		return !excepted
	}
	return excepted // nobody, except these
}

// permissionRules holds an object's stored rules, keyed by permission key. A key
// with no stored row reads as the zero AudienceRule (everyone), so absence is the
// default and a lookup never fails.
type permissionRules struct {
	rules map[string]AudienceRule
}

func (p permissionRules) ruleFor(key string) AudienceRule { return p.rules[key] }

// permHolder is any object that carries its own rules — the generic constraint for
// a Permission's object. Embedding permissionRules satisfies it.
type permHolder interface {
	ruleFor(key string) AudienceRule
}

// Permission is one configurable permission of type T: a stable key (its storage
// name and the word the user types), a human label, an optional privileged party
// the type recognises, and the error used when the rule denies. The decision shape
// — admin, or a privileged party, or the rule allows it — is written once, in
// Check; a Permission supplies only what differs.
type Permission[T permHolder] struct {
	Key        string
	Label      string
	Privileged func(obj T, user User) bool // nil: only admins override the rule
	Deny       error
}

// Check returns nil if user may do what this permission guards on obj, and Deny
// otherwise.
func (p Permission[T]) Check(obj T, user User) error {
	switch {
	case user.IsAdmin():
		return nil
	case p.Privileged != nil && p.Privileged(obj, user):
		return nil
	case obj.ruleFor(p.Key).Allows(user.ID):
		return nil
	default:
		return p.Deny
	}
}

// PermissionSet is every permission a type has, plus the object_type token its
// rules are stored under. That token is the one place a type's persistence name is
// written — a stable string, deliberately decoupled from the Go type name so a
// rename never orphans stored rows. A type exposes its set from a Permissions
// method, so the set is discoverable from the object.
type PermissionSet[T permHolder] struct {
	ObjectType string
	Perms      []Permission[T]
}

// PermissionSetting is the resolved form of one rule that the terminal sees:
// usernames, never user IDs.
type PermissionSetting struct {
	// Key identifies which permission this is; it matches the descriptor's Key.
	Key string
	// Label is the human-readable description shown when listing permissions.
	Label string
	// Base is the rule's default stance before exceptions are applied.
	Base DefaultAudience
	// Except names the members who flip the base stance, by username.
	Except []string
}

// permissionSettings resolves each of obj's permissions and its current rule into
// the form the terminal shows.
func permissionSettings[T permHolder](ctx context.Context, users Store, set PermissionSet[T], obj T) ([]PermissionSetting, error) {
	settings := make([]PermissionSetting, 0, len(set.Perms))
	for _, p := range set.Perms {
		rule := obj.ruleFor(p.Key)
		setting := PermissionSetting{Key: p.Key, Label: p.Label, Base: rule.Base}
		for _, id := range rule.Exceptions {
			user, err := users.GetUserByID(ctx, id)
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

// setPermission stores a new rule for one permission of an object, after checking
// that the type has that permission and that every named user exists. The caller
// must already have checked the actor's manage right.
func setPermission[T permHolder](ctx context.Context, store Store, set PermissionSet[T], objectID int, key string, base DefaultAudience, except []string) error {
	keys := make([]string, len(set.Perms))
	for i, p := range set.Perms {
		keys[i] = p.Key
	}
	if !slices.Contains(keys, key) {
		return fmt.Errorf("%w %q (expected: %s)", ErrUnknownPermission, key, strings.Join(keys, ", "))
	}
	rule := AudienceRule{Base: base}
	for _, name := range except {
		user, err := store.GetUserByUsername(ctx, name)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		rule.Exceptions = append(rule.Exceptions, user.ID)
	}
	return store.SetRule(ctx, set.ObjectType, objectID, key, rule)
}

var boardPost = Permission[Board]{
	Key:   "post",
	Label: "Who may post here",
	Deny:  ErrBoardClosed, // no Privileged: a closed board is admins-only
}

var boardPermissions = PermissionSet[Board]{
	ObjectType: "board",
	Perms:      []Permission[Board]{boardPost},
}

// Permissions returns the permissions every board has.
func (Board) Permissions() PermissionSet[Board] { return boardPermissions }

// CanPost reports whether the board's rule lets user post in it. It says nothing
// about whether the board is archived.
func (b Board) CanPost(user User) error { return boardPost.Check(b, user) }

var topicPost = Permission[Thread]{
	Key:   "post",
	Label: "Who may post in this topic",
	Deny:  ErrTopicLocked, // no Privileged: a locked topic is admins-only
}

var topicPermissions = PermissionSet[Thread]{
	ObjectType: "thread",
	Perms:      []Permission[Thread]{topicPost},
}

// Permissions returns the permissions every topic has.
func (Thread) Permissions() PermissionSet[Thread] { return topicPermissions }

// CanPost reports whether the topic's own rule lets user reply to it. The board's
// rule applies as well.
func (t Thread) CanPost(user User) error { return topicPost.Check(t, user) }

// RoomPermissions lists a room's permissions and their current rules. Any
// active member may read them; changing them needs the manage right.
func (s *Session) RoomPermissions(ctx context.Context, roomID int) ([]PermissionSetting, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	room, err := s.room(ctx, roomID)
	if err != nil {
		return nil, err
	}
	return permissionSettings(ctx, s.forum.store, room.Permissions(), room)
}

// SetRoomPermission changes one of a room's rules.
func (s *Session) SetRoomPermission(ctx context.Context, roomID int, key string, base DefaultAudience, except []string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	room, err := s.room(ctx, roomID)
	if err != nil {
		return err
	}
	if err := room.CanManage(user); err != nil {
		return err
	}
	s.forum.admission.Lock()
	defer s.forum.admission.Unlock()
	if err := setPermission(ctx, s.forum.store, room.Permissions(), roomID, key, base, except); err != nil {
		return err
	}
	// Presence must stay honest: anyone inside who the new rule keeps out is
	// removed, which ends their subscription so they stop hearing the room and
	// can no longer say anything in it. Owners and administrators always pass
	// CanEnter, so they are never evicted. Only the enter rule can evict (place
	// leaves CanEnter unchanged), so this runs after every rule change. It all
	// runs under admission, which keeps a concurrent JoinRoom from slipping in
	// after the occupant snapshot.
	updated, err := s.room(ctx, roomID)
	if err != nil {
		return err
	}
	var evict []int
	for _, occupant := range s.forum.hub.Occupants(roomID) {
		occupantUser, err := s.forum.store.GetUserByID(ctx, occupant.UserID)
		if err != nil {
			return err
		}
		if updated.CanEnter(occupantUser) != nil {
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
	board, err := s.board(ctx, boardID)
	if err != nil {
		return nil, err
	}
	return permissionSettings(ctx, s.forum.store, board.Permissions(), board)
}

// SetBoardPermission changes one of a board's rules.
func (s *Session) SetBoardPermission(ctx context.Context, boardID int, key string, base DefaultAudience, except []string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	board, err := s.board(ctx, boardID)
	if err != nil {
		return err
	}
	if err := board.CanManage(user); err != nil {
		return err
	}
	return setPermission(ctx, s.forum.store, board.Permissions(), boardID, key, base, except)
}

// TopicPermissions lists a topic's permissions and their current rules.
func (s *Session) TopicPermissions(ctx context.Context, topicID int) ([]PermissionSetting, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	thread, err := s.thread(ctx, topicID)
	if err != nil {
		return nil, err
	}
	return permissionSettings(ctx, s.forum.store, thread.Permissions(), thread)
}

// SetTopicPermission changes one of a topic's rules.
func (s *Session) SetTopicPermission(ctx context.Context, topicID int, key string, base DefaultAudience, except []string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	thread, err := s.thread(ctx, topicID)
	if err != nil {
		return err
	}
	if err := thread.CanManage(user); err != nil {
		return err
	}
	return setPermission(ctx, s.forum.store, thread.Permissions(), topicID, key, base, except)
}
