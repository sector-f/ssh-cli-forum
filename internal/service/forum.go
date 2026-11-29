package service

import "time"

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

// StatusAt reports an invite's human-readable status at time now. Precedence,
// highest first: revoked, expired, redeemed ("redeemed by <user>"), available.
func (i Invite) StatusAt(now time.Time) string {
	switch {
	case !i.RevokedAt.IsZero():
		return "revoked"
	case now.After(i.ExpiresAt):
		return "expired"
	case i.RedeemedBy != "":
		return "redeemed by " + i.RedeemedBy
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
