package service

import (
	"context"
	"time"
)

// Store is everything the service needs from persistence. The store enforces
// the invariants documented below atomically. The service validates input but
// does not re-check those invariants, so if a store skips one, concurrent
// callers can silently break that guarantee.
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

	// SetUserKey replaces an account's public key. It returns ErrUserNotFound
	// for an unknown username and refuses an empty key.
	SetUserKey(ctx context.Context, username string, pubKey []byte) error

	// SetUserBio stores the text shown on the user's profile.
	SetUserBio(ctx context.Context, userID int, bio string) error

	// SetUserTimezone stores the name of the time zone the user's times are shown
	// in.
	SetUserTimezone(ctx context.Context, userID int, name string) error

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
	UpdateLastSeen(ctx context.Context, userID int) (previous time.Time, err error)

	// Boards and threads

	CreateBoard(ctx context.Context, slug, name, description string) error
	SetBoardStatus(ctx context.Context, slug, status string) error
	ListBoards(ctx context.Context) ([]Board, error)
	GetBoardByID(ctx context.Context, id int) (Board, error)
	GetBoardBySlug(ctx context.Context, slug string) (Board, error)
	GetThreadByID(ctx context.Context, id int) (Thread, error)
	CreateThreadWithBody(ctx context.Context, title, body string, boardID, authorID int) (int, error)
	ListThreads(ctx context.Context, boardID int) ([]ThreadListing, error)
	RecentThreads(ctx context.Context, limit int) ([]ThreadListing, error)
	DeleteThread(ctx context.Context, id int) error
	CreateReply(ctx context.Context, threadID, authorID int, body string) error
	ListReplies(ctx context.Context, threadID int) ([]Reply, error)
	GetReplyByID(ctx context.Context, id int) (Reply, error)
	DeleteReply(ctx context.Context, id int) error

	// Rooms

	GetUserRoom(ctx context.Context, username string) (Room, error)
	GetRoomByID(ctx context.Context, id int) (Room, error)
	UpdateRoomDescription(ctx context.Context, roomID int, description string) error
	CreateItem(ctx context.Context, roomID, creatorID int, name, slug, description string) error
	ListItems(ctx context.Context, roomID int) ([]Item, error)
	GetItemBySlug(ctx context.Context, roomID int, slug string) (Item, error)
	DeleteItem(ctx context.Context, roomID int, slug string) error

	// Conversations

	// CreateConversation stores the conversation, both members and the first
	// message in one transaction and returns the conversation's ID.
	CreateConversation(ctx context.Context, subject, body string, startedBy, otherUserID int) (int, error)
	ListUserConversations(ctx context.Context, userID int) ([]ConversationListing, error)

	// OtherConversationMember returns the ID of the member of the conversation who
	// is not userID.
	OtherConversationMember(ctx context.Context, conversationID, userID int) (int, error)

	// MarkConversationRead sets the user's last read message in the conversation to
	// its newest one. It returns ErrConversationNotFound if the user is not a
	// member.
	MarkConversationRead(ctx context.Context, userID, conversationID int) error

	// ActivitySince counts the threads and replies that users other than userID
	// wrote after since, leaving out deleted threads and replies. It also counts
	// the conversations in which userID has unread messages, regardless of when
	// those messages were written.
	ActivitySince(ctx context.Context, userID int, since time.Time) (Activity, error)
	// GetConversation returns ErrConversationNotFound if the user is not a member.
	GetConversation(ctx context.Context, userID, conversationID int) (Conversation, error)
	CreateConversationMessage(ctx context.Context, conversationID, authorID int, body string) error
	ListConversationMessages(ctx context.Context, conversationID int) ([]ConversationMessage, error)

	// Permissions

	// Rule returns the stored rule for one permission of one object. If the
	// permission has no row, Rule returns the zero Rule (everyone) instead of an
	// error.
	Rule(ctx context.Context, objectType string, objectID int, key string) (Rule, error)
	// SetRule replaces the rule for one (objectType, objectID, permission). It is
	// the only way to write a rule.
	SetRule(ctx context.Context, objectType string, objectID int, permission string, rule Rule) error
}
