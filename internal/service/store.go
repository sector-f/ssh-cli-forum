package service

import (
	"context"
	"time"
)

// Store is everything the service needs from persistence. The store enforces
// the invariants documented below atomically; the service validates input and
// does not re-check them, so a store that skips one silently loses the guarantee
// under concurrent callers.
type Store interface {
	// Accounts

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

	// RevokeInvite revokes an unredeemed invite. It returns ErrInviteInvalid for
	// an unknown code and ErrInviteRedeemed if the invite has already been used.
	// Revoking an already-revoked invite is a no-op.
	RevokeInvite(ctx context.Context, code string) error

	GetUserByUsername(ctx context.Context, username string) (User, error)
	GetUserByID(ctx context.Context, id int) (User, error)
	ListUsers(ctx context.Context) ([]User, error)
	ListInvites(ctx context.Context) ([]Invite, error)
	AuthenticateUser(ctx context.Context, username string, givenKey []byte) (User, bool, error)
	UpdateLastSeen(ctx context.Context, userID int) error

	// Boards and threads

	CreateBoard(ctx context.Context, slug, name, description string) error
	SetBoardStatus(ctx context.Context, slug, status string) error
	ListBoards(ctx context.Context) ([]BoardListing, error)
	GetBoardByID(ctx context.Context, id int) (Board, error)
	GetBoardBySlug(ctx context.Context, slug string) (Board, error)
	GetThreadByID(ctx context.Context, id int) (Thread, error)
	CreateThreadWithBody(ctx context.Context, title, body string, boardID, authorID int) (int, error)
	ListThreads(ctx context.Context, boardID int) ([]ThreadListing, error)
	RecentThreads(ctx context.Context, limit int) ([]ThreadListing, error)
	DeleteThread(ctx context.Context, id int) error
	CreateComment(ctx context.Context, threadID, authorID int, body string) error
	ListComments(ctx context.Context, threadID int) ([]Comment, error)
	GetCommentByID(ctx context.Context, id int) (Comment, error)
	DeleteComment(ctx context.Context, id int) error

	// Rooms

	GetWorldUserRoom(ctx context.Context, username string) (WorldRoom, error)
	GetWorldRoomByID(ctx context.Context, id int) (WorldRoom, error)
	UpdateWorldRoomDescription(ctx context.Context, roomID int, description string) error
	CreateWorldItem(ctx context.Context, roomID, creatorID int, name, slug, description string) error
	ListWorldItems(ctx context.Context, roomID int) ([]WorldItem, error)
	GetWorldItemBySlug(ctx context.Context, roomID int, slug string) (WorldItem, error)
	DeleteWorldItem(ctx context.Context, roomID int, slug string) error

	// Conversations

	// CreateConversation stores the conversation, both members and the first
	// message in one transaction and returns the conversation's ID.
	CreateConversation(ctx context.Context, subject, body string, startedBy, otherUserID int) (int, error)
	ListUserConversations(ctx context.Context, userID int) ([]ConversationListing, error)
	// GetConversation returns ErrConversationNotFound if the user is not a member.
	GetConversation(ctx context.Context, userID, conversationID int) (Conversation, error)
	CreateConversationMessage(ctx context.Context, conversationID, authorID int, body string) error
	ListConversationMessages(ctx context.Context, conversationID int) ([]ConversationMessage, error)

	// Permissions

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
