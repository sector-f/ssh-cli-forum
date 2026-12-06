package service

import (
	"context"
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

	ErrBoardNotFound      = errors.New("board not found")
	ErrThreadNotFound     = errors.New("topic not found")
	ErrCommentNotFound    = errors.New("reply not found")
	ErrPermissionDenied   = errors.New("permission denied")
	ErrBoardArchived      = errors.New("this board is archived")
	ErrBoardClosed        = errors.New("posting is closed in this board")
	ErrTopicLocked        = errors.New("this topic is locked")
	ErrAdminExists        = errors.New("an administrator account already exists")
	ErrLastAdmin          = errors.New("cannot remove the last administrator")
	ErrInvalidStatus      = errors.New("status must be active or suspended")
	ErrInvalidRole        = errors.New("role must be member or admin")
	ErrInvalidBoardSlug   = errors.New("invalid board slug")
	ErrEmptyBoardName     = errors.New("board name cannot be empty")
	ErrInvalidBoardStatus = errors.New("board status must be active, read_only, or archived")
	ErrEmptyThreadTitle   = errors.New("topic title cannot be empty")
	ErrEmptyCommentBody   = errors.New("reply cannot be empty")

	ErrUnknown = errors.New("unknown error")
)

// AccountStore persists accounts and invitations. AccountService validates input
// and chooses the use case, but it does NOT re-check the invariants below: the
// store must enforce them atomically, so a store that skips one silently loses
// the guarantee under concurrent callers.
type AccountStore interface {
	CreateInvite(ctx context.Context, code string, expiresAt time.Time) error

	// CreateUser registers a user against an invitation in one transaction.
	// It returns, in this order of precedence: ErrInviteInvalid (no such code),
	// then the result of Invite.RedeemableAt (ErrInviteUsed, ErrInviteRevoked,
	// ErrInviteExpired), and finally ErrUserExists (username taken,
	// case-insensitively). A failed call must not consume the invitation.
	CreateUser(ctx context.Context, username string, pubKey []byte, inviteCode, role string) error

	// BootstrapAdmin creates the first administrator together with its invite.
	// It returns ErrAdminExists if any account with the admin role already
	// exists (suspended or not), and ErrUserExists if the username is taken.
	BootstrapAdmin(ctx context.Context, username string, pubKey []byte) error

	// SetUserStatus changes an account's status. It returns ErrUserNotFound for
	// an unknown username and ErrLastAdmin if the change would leave the forum
	// with no active administrator.
	SetUserStatus(ctx context.Context, username, status string) error
}

// UserAuthenticator verifies stored credentials and records successful logins.
// Account-access policy is applied by the caller using the returned account.
type UserAuthenticator interface {
	AuthenticateUser(ctx context.Context, username string, givenKey []byte) (User, bool, error)
	UpdateLastSeen(ctx context.Context, userID int) error
}

type UserService interface {
	AccountStore
	GetUserByUsername(ctx context.Context, username string) (User, error)
	ListUsers(ctx context.Context) ([]User, error)
	ListInvites(ctx context.Context) ([]Invite, error)
	// RevokeInvite revokes an unredeemed invite. It returns ErrInviteInvalid for
	// an unknown code and ErrInviteRedeemed if the invite has already been used.
	// Revoking an already-revoked invite is a no-op.
	RevokeInvite(ctx context.Context, code string) error
	GetUserByID(ctx context.Context, id int) (User, error)
	UserAuthenticator
}
type BoardAdminStore interface {
	CreateBoardWithDetails(ctx context.Context, slug, name, description string, sortOrder, createdBy int) error
	SetBoardStatus(ctx context.Context, slug, status string) error
}

type BoardService interface {
	BoardAdminStore
	ListBoards(ctx context.Context) ([]BoardListing, error)
	GetBoardByID(ctx context.Context, id int) (Board, error)
	GetBoardBySlug(ctx context.Context, slug string) (Board, error)
	GetThreadByID(ctx context.Context, id int) (Thread, error)
	CreateComment(ctx context.Context, threadID, authorID int, body string) error
	CreateThreadWithBody(ctx context.Context, title, body string, boardID, authorID int) (int, error)
	ListThreadsPage(ctx context.Context, boardID, page, pageSize int) ([]ThreadListing, int, error)
	RecentThreads(ctx context.Context, limit int) ([]ThreadListing, error)
	DeleteThread(ctx context.Context, id int) error
	ListCommentsPage(ctx context.Context, threadID, page, pageSize int) ([]Comment, int, error)
	GetCommentByID(ctx context.Context, id int) (Comment, error)
	DeleteComment(ctx context.Context, id int) error
}

// UserSession is the application-facing account contract exposed to a terminal
// session. Session implements it with actor authorization rather than exposing
// the store directly, so it lists only the operations a session may perform —
// not the full UserService persistence contract.
type UserSession interface {
	GetUserByID(ctx context.Context, id int) (User, error)
	GetUserProfileByUsername(ctx context.Context, username string) (UserProfile, error)
	ListUserProfiles(ctx context.Context) ([]UserProfile, error)
	ListInvites(ctx context.Context) ([]Invite, error)
	RevokeInvite(ctx context.Context, code string) error
	ListUsers(ctx context.Context) ([]User, error)
	CreateInvite(ctx context.Context, code string, expiresAt time.Time) error
	SetUserStatus(ctx context.Context, username, status string) error
}

// BoardSession is the application-facing forum contract exposed to a terminal
// session. Like UserSession, it enumerates only the operations a session may
// perform rather than embedding the BoardService persistence contract, so a new
// store method is never exposed to callers without a deliberate addition here.
// Session implements the mutations with actor authorization.
type BoardSession interface {
	ListBoards(ctx context.Context) ([]BoardListing, error)
	GetBoardByID(ctx context.Context, id int) (Board, error)
	GetBoardBySlug(ctx context.Context, slug string) (Board, error)
	GetThreadByID(ctx context.Context, id int) (Thread, error)
	ListThreadsPage(ctx context.Context, boardID, page, pageSize int) ([]ThreadListing, int, error)
	RecentThreads(ctx context.Context, limit int) ([]ThreadListing, error)
	ListCommentsPage(ctx context.Context, threadID, page, pageSize int) ([]Comment, int, error)
	CreateThreadWithBody(ctx context.Context, title, body string, boardID, authorID int) (int, error)
	CreateComment(ctx context.Context, threadID, authorID int, body string) error
	DeleteThread(ctx context.Context, id int) error
	DeleteComment(ctx context.Context, id int) error
	CreateBoardWithDetails(ctx context.Context, slug, name, description string, sortOrder, createdBy int) error
	SetBoardStatus(ctx context.Context, slug, status string) error
	BoardPermissions(ctx context.Context, boardID int) ([]PermissionSetting, error)
	SetBoardPermission(ctx context.Context, boardID int, key string, base DefaultAudience, except []string) error
	TopicPermissions(ctx context.Context, topicID int) ([]PermissionSetting, error)
	SetTopicPermission(ctx context.Context, topicID int, key string, base DefaultAudience, except []string) error
}
