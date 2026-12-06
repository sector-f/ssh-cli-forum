package service

import (
	"errors"
	"time"
)

const SignupUsername = "signup"

var (
	ErrUserExists       = errors.New("username already exists")
	ErrUsernameInvalid  = errors.New("username is not valid")
	ErrUsernameTooShort = errors.New("username is too short")
	ErrUsernameTooLong  = errors.New("username is too long")
	ErrUserNotFound     = errors.New("user not found")
	ErrUserSuspended    = errors.New("user account is suspended")

	ErrInviteUsed    = errors.New("invite code has already been used")
	ErrInviteExpired = errors.New("invite code has expired")
	ErrInviteInvalid = errors.New("invalid invite code")
	ErrInviteRevoked = errors.New("invite code has been revoked")

	// ErrInviteRedeemed is returned when revoking an invite that has already
	// been used to register an account.
	ErrInviteRedeemed = errors.New("invite has already been redeemed and cannot be revoked")

	ErrBoardNotFound    = errors.New("board not found")
	ErrThreadNotFound   = errors.New("topic not found")
	ErrCommentNotFound  = errors.New("reply not found")
	ErrPermissionDenied = errors.New("permission denied")
	ErrBoardArchived    = errors.New("this board is archived")
	ErrBoardClosed      = errors.New("posting is closed in this board")
	ErrTopicLocked      = errors.New("this topic is locked")
	ErrAdminExists      = errors.New("an administrator account already exists")
	ErrLastAdmin        = errors.New("cannot remove the last administrator")
	ErrInvalidStatus    = errors.New("status must be active or suspended")
	ErrInvalidBoardSlug = errors.New("invalid board slug")
	ErrEmptyBoardName   = errors.New("board name cannot be empty")
	ErrEmptyThreadTitle = errors.New("topic title cannot be empty")
	ErrEmptyCommentBody = errors.New("reply cannot be empty")
)

const (
	RoleMember = "member"
	RoleAdmin  = "admin"

	StatusActive    = "active"
	StatusSuspended = "suspended"

	BoardActive   = "active"
	BoardArchived = "archived"
)

type Invite struct {
	Code       string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	RedeemedBy string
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
	ID         int
	Username   string
	Role       string
	Status     string
	CreatedAt  time.Time
	LastSeenAt time.Time
}

// UserProfile is the subset of account information visible to other members.
// It deliberately excludes internal identifiers, credentials, and account state.
type UserProfile struct {
	Username   string
	Role       string
	JoinedAt   time.Time
	LastSeenAt time.Time
}

type BoardListing struct {
	ID          int
	Slug        string
	Name        string
	Description string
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
