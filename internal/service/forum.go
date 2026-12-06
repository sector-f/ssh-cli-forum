package service

import (
	"errors"
	"time"
)

const (
	RoleMember = "member"
	RoleAdmin  = "admin"

	StatusActive    = "active"
	StatusSuspended = "suspended"

	BoardActive   = "active"
	BoardReadOnly = "read_only"
	BoardArchived = "archived"
)

type Invite struct {
	Code       string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	RedeemedBy string
	RedeemedAt time.Time
	RevokedAt  time.Time
}

// RedeemableAt reports whether the invite can be used to register at time now,
// and if not, why. This is the single definition of invite precedence, highest
// first: redeemed (ErrInviteUsed), revoked (ErrInviteRevoked), expired
// (ErrInviteExpired). A redeemed invite stays "redeemed" even if it later
// expires, so the record of who used it is never hidden. Both StatusAt (display)
// and the store's CreateUser (enforcement) use it.
func (i Invite) RedeemableAt(now time.Time) error {
	switch {
	case i.RedeemedBy != "":
		return ErrInviteUsed
	case !i.RevokedAt.IsZero():
		return ErrInviteRevoked
	case now.After(i.ExpiresAt):
		return ErrInviteExpired
	default:
		return nil
	}
}

// StatusAt reports an invite's human-readable status at time now, derived from
// RedeemableAt.
func (i Invite) StatusAt(now time.Time) string {
	switch err := i.RedeemableAt(now); {
	case errors.Is(err, ErrInviteUsed):
		return "redeemed by " + i.RedeemedBy
	case errors.Is(err, ErrInviteRevoked):
		return "revoked"
	case errors.Is(err, ErrInviteExpired):
		return "expired"
	default:
		return "available"
	}
}

type User struct {
	ID          int
	Username    string
	DisplayName string
	Role        string
	Status      string
	CreatedAt   time.Time
	LastSeenAt  time.Time
}

// UserProfile is the subset of account information visible to other members.
// It deliberately excludes internal identifiers, credentials, and account state.
type UserProfile struct {
	Username    string
	DisplayName string
	Role        string
	JoinedAt    time.Time
	LastSeenAt  time.Time
}

type BoardListing struct {
	ID          int
	Slug        string
	Name        string
	Description string
	SortOrder   int
	Status      string
}

type Board struct {
	permissionRules // filled by Session.GetBoardByID

	ID          int
	Slug        string
	Name        string
	Description string
	Status      string
}

type ThreadListing struct {
	ID             int
	BoardID        int
	BoardSlug      string
	Title          string
	Author         User
	Body           string
	ReplyCount     int
	CreatedAt      time.Time
	LastActivityAt time.Time
}

type Thread struct {
	permissionRules // filled by Session.GetThreadByID

	ID             int
	BoardID        int
	Title          string
	Author         User
	Body           string
	CreatedAt      time.Time
	LastActivityAt time.Time
}

type Comment struct {
	ID       int
	ThreadID int
	Author   User
	Body     string
	PostedAt time.Time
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
	ObjectType: "topic",
	Perms:      []Permission[Thread]{topicPost},
}

// Permissions returns the permissions every topic has.
func (Thread) Permissions() PermissionSet[Thread] { return topicPermissions }

// CanPost reports whether the topic's own rule lets user reply to it. The board's
// rule applies as well.
func (t Thread) CanPost(user User) error { return topicPost.Check(t, user) }
