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
	case user.HasCapability(CapabilityAdmin):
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

// PermissionStore persists the rules of every permissioned object.
type PermissionStore interface {
	// RulesFor returns every stored rule for one object, keyed by permission. A
	// permission with no row is simply absent from the map; the loader defaults it
	// to the zero AudienceRule (everyone). This is the read path the object loaders
	// use to fill their holders — enforcement never calls the store.
	RulesFor(ctx context.Context, objectType string, objectID int) (map[string]AudienceRule, error)
	// SetRule replaces the rule for one (objectType, objectID, permission). It is
	// the only write path.
	SetRule(ctx context.Context, objectType string, objectID int, permission string, rule AudienceRule) error
	// DeleteRules removes every rule for an object (call when the object is
	// deleted, so rows do not orphan — there are no cross-table foreign keys).
	DeleteRules(ctx context.Context, objectType string, objectID int) error
}

// permissionSettings resolves each of obj's permissions and its current rule into
// the form the terminal shows.
func permissionSettings[T permHolder](ctx context.Context, users UserService, set PermissionSet[T], obj T) ([]PermissionSetting, error) {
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
func setPermission[T permHolder](ctx context.Context, store PermissionStore, users UserService, set PermissionSet[T], objectID int, key string, base DefaultAudience, except []string) error {
	keys := make([]string, len(set.Perms))
	for i, p := range set.Perms {
		keys[i] = p.Key
	}
	if !slices.Contains(keys, key) {
		return fmt.Errorf("%w %q (expected: %s)", ErrUnknownPermission, key, strings.Join(keys, ", "))
	}
	rule := AudienceRule{Base: base}
	for _, name := range except {
		user, err := users.GetUserByUsername(ctx, name)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		rule.Exceptions = append(rule.Exceptions, user.ID)
	}
	return store.SetRule(ctx, set.ObjectType, objectID, key, rule)
}
