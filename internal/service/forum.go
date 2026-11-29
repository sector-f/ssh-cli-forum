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
	ID          int
	Slug        string
	Name        string
	Description string
	Status      string
}

type ThreadListing struct {
	ID             int
	BoardID        int
	Title          string
	Author         User
	Body           string
	ReplyCount     int
	CreatedAt      time.Time
	LastActivityAt time.Time
}

type Thread struct {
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
