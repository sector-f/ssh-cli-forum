package service

import (
	"context"
	"errors"
	"strings"
	"time"
)

var (
	ErrConversationNotFound     = errors.New("conversation not found")
	ErrConversationWithSelf     = errors.New("you cannot start a conversation with yourself")
	ErrEmptyConversationSubject = errors.New("subject cannot be empty")
	ErrEmptyConversationMessage = errors.New("message cannot be empty")
)

// Conversation is a private, persistent exchange between two members. DisplayID
// is the viewing member's own numbering; the real row ID is internal.
type Conversation struct {
	ID             int
	DisplayID      int
	Subject        string
	StartedBy      User
	CreatedAt      time.Time
	LastActivityAt time.Time
}

// ConversationListing is one line of a member's conversation list.
type ConversationListing struct {
	DisplayID      int
	Subject        string
	OtherUsername  string
	LastActivityAt time.Time
	MessageCount   int
}

type ConversationMessage struct {
	ID       int
	Author   User
	Body     string
	PostedAt time.Time
}

type ConversationStore interface {
	CreateConversation(ctx context.Context, subject string, startedBy, user1ID, user2ID int) (conversationID, display1, display2 int, err error)
	ListUserConversations(ctx context.Context, userID int) ([]ConversationListing, error)
	ListUserConversationsWith(ctx context.Context, userID, otherUserID int) ([]ConversationListing, error)
	GetConversationByDisplayID(ctx context.Context, userID, displayID int) (Conversation, error)
	CreateConversationMessage(ctx context.Context, conversationID, authorID int, body string) error
	ListConversationMessages(ctx context.Context, conversationID, page, pageSize int) ([]ConversationMessage, int, error)
}

// ConversationAccess is the authenticated interface used by a terminal session.
// Display IDs are always the acting member's own numbering.
type ConversationAccess interface {
	StartConversation(ctx context.Context, otherUsername, subject string) (displayID int, err error)
	ListConversations(ctx context.Context) ([]ConversationListing, error)
	ListConversationsWith(ctx context.Context, otherUsername string) ([]ConversationListing, error)
	GetConversation(ctx context.Context, displayID int) (Conversation, error)
	SendMessage(ctx context.Context, displayID int, body string) error
	ListMessages(ctx context.Context, displayID, page, pageSize int) ([]ConversationMessage, int, error)
}

type ConversationService struct {
	store ConversationStore
	users UserService
}

func NewConversationService(store ConversationStore, users UserService) *ConversationService {
	return &ConversationService{store: store, users: users}
}

func (s *ConversationService) NewSession(actorID int) *ConversationSession {
	return &ConversationSession{store: s.store, users: s.users, actorID: actorID}
}

// ConversationSession is scoped to one actor. Every method resolves the actor,
// and conversations are only ever looked up through the actor's own membership,
// so a conversation the actor is not in simply does not exist for them. There is
// deliberately no administrator override.
type ConversationSession struct {
	store   ConversationStore
	users   UserService
	actorID int
}

var _ ConversationAccess = (*ConversationSession)(nil)

func (s *ConversationSession) actor(ctx context.Context) (User, error) {
	return ResolveActor(ctx, s.users, s.actorID)
}

// StartConversation always creates a new conversation with the named member.
func (s *ConversationSession) StartConversation(ctx context.Context, otherUsername, subject string) (int, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return 0, err
	}
	other, err := s.users.GetUserByUsername(ctx, otherUsername)
	if err != nil {
		return 0, err
	}
	if other.ID == user.ID {
		return 0, ErrConversationWithSelf
	}
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return 0, ErrEmptyConversationSubject
	}
	_, display, _, err := s.store.CreateConversation(ctx, subject, user.ID, user.ID, other.ID)
	return display, err
}

func (s *ConversationSession) ListConversations(ctx context.Context) ([]ConversationListing, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return nil, err
	}
	return s.store.ListUserConversations(ctx, user.ID)
}

func (s *ConversationSession) ListConversationsWith(ctx context.Context, otherUsername string) ([]ConversationListing, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return nil, err
	}
	other, err := s.users.GetUserByUsername(ctx, otherUsername)
	if err != nil {
		return nil, err
	}
	return s.store.ListUserConversationsWith(ctx, user.ID, other.ID)
}

func (s *ConversationSession) GetConversation(ctx context.Context, displayID int) (Conversation, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return Conversation{}, err
	}
	return s.store.GetConversationByDisplayID(ctx, user.ID, displayID)
}

func (s *ConversationSession) SendMessage(ctx context.Context, displayID int, body string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	conversation, err := s.store.GetConversationByDisplayID(ctx, user.ID, displayID)
	if err != nil {
		return err
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return ErrEmptyConversationMessage
	}
	return s.store.CreateConversationMessage(ctx, conversation.ID, user.ID, body)
}

func (s *ConversationSession) ListMessages(ctx context.Context, displayID, page, pageSize int) ([]ConversationMessage, int, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return nil, 0, err
	}
	conversation, err := s.store.GetConversationByDisplayID(ctx, user.ID, displayID)
	if err != nil {
		return nil, 0, err
	}
	return s.store.ListConversationMessages(ctx, conversation.ID, page, pageSize)
}
