package service

import (
	"errors"
	"fmt"
	"time"
)

const SignupUsername = "signup"

// ErrNotFound reports that something does not exist. The service has a more
// specific error for each kind of object, and each of those errors wraps
// ErrNotFound.
var ErrNotFound = errors.New("not found")

var (
	ErrUserExists       = errors.New("username already exists")
	ErrUsernameInvalid  = errors.New("username is not valid")
	ErrUsernameTooShort = errors.New("username is too short")
	ErrUsernameTooLong  = errors.New("username is too long")
	ErrUserNotFound     = fmt.Errorf("user %w", ErrNotFound)
	ErrUserSuspended    = errors.New("user account is suspended")

	ErrInviteUsed    = errors.New("invite code has already been used")
	ErrInviteExpired = errors.New("invite code has expired")
	ErrInviteInvalid = errors.New("invalid invite code")
	ErrInviteRevoked = errors.New("invite code has been revoked")

	// ErrInviteRedeemed is returned when revoking an invite that has already
	// been used to register an account.
	ErrInviteRedeemed = errors.New("invite has already been redeemed and cannot be revoked")

	ErrBoardNotFound    = fmt.Errorf("board %w", ErrNotFound)
	ErrThreadNotFound   = fmt.Errorf("thread %w", ErrNotFound)
	ErrReplyNotFound    = fmt.Errorf("reply %w", ErrNotFound)
	ErrPermissionDenied = errors.New("permission denied")
	ErrBoardArchived    = errors.New("this board is archived")
	ErrBoardClosed      = errors.New("posting is closed in this board")
	ErrThreadLocked     = errors.New("this thread is locked")
	ErrAdminExists      = errors.New("an administrator account already exists")
	ErrLastAdmin        = errors.New("cannot remove the last administrator")
	ErrInvalidStatus    = errors.New("status must be active or suspended")
	ErrInvalidBoardSlug = errors.New("invalid board slug")
	ErrEmptyBoardName   = errors.New("board name cannot be empty")
	ErrEmptyThreadTitle = errors.New("thread title cannot be empty")
	ErrEmptyReplyBody   = errors.New("reply cannot be empty")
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
	ExpiresAt  time.Time
	RedeemedBy string
	RevokedAt  time.Time
}

// RedeemableAt reports whether the invite can be used to register at time now,
// and if not, why. It is the single definition of invite precedence, from
// highest to lowest: redeemed (ErrInviteUsed), revoked (ErrInviteRevoked), and
// expired (ErrInviteExpired). A redeemed invite stays "redeemed" even if it
// later expires, so the record of who used it is never hidden. StatusAt uses
// RedeemableAt for display, and the store's CreateUser uses it for enforcement.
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
	Timezone   string // an IANA zone name, such as "America/New_York"
	Bio        string
}

// Location returns the member's time zone, or UTC if the stored name no longer
// loads.
func (u User) Location() *time.Location {
	location, err := time.LoadLocation(u.Timezone)
	if err != nil {
		return time.UTC
	}
	return location
}

// UserProfile is what other members may see of an account.
type UserProfile struct {
	Username   string
	Role       string
	JoinedAt   time.Time
	LastSeenAt time.Time
	Online     bool // has a connection open now
	Bio        string
}

type Board struct {
	ID          int
	Slug        string
	Name        string
	Description string
	Status      string
}

type ThreadListing struct {
	Thread
	BoardSlug  string
	ReplyCount int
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

type Reply struct {
	ID       int
	ThreadID int
	Author   User
	Body     string
	PostedAt time.Time
}
