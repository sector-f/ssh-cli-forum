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

// Conversation is a private, persistent exchange between two members.
type Conversation struct {
	ID             int
	Subject        string
	StartedBy      User
	CreatedAt      time.Time
	LastActivityAt time.Time
}

// ConversationListing is one line of a member's conversation list.
type ConversationListing struct {
	ID             int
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

// ConversationAccess is the authenticated interface used by a terminal session.
type ConversationAccess interface {
	StartConversation(ctx context.Context, otherUsername, subject, body string) (conversationID int, err error)
	ListConversations(ctx context.Context) ([]ConversationListing, error)
	GetConversation(ctx context.Context, conversationID int) (Conversation, error)
	SendMessage(ctx context.Context, conversationID int, body string) error
	ListMessages(ctx context.Context, conversationID int) ([]ConversationMessage, error)
}

type ConversationService struct {
	store Store
}

func NewConversationService(store Store) *ConversationService {
	return &ConversationService{store: store}
}

func (s *ConversationService) NewSession(actorID int) *ConversationSession {
	return &ConversationSession{store: s.store, actorID: actorID}
}

// ConversationSession is scoped to one actor. Every method resolves the actor,
// and conversations are only ever looked up through the actor's own membership,
// so a conversation the actor is not in simply does not exist for them. There is
// deliberately no administrator override.
type ConversationSession struct {
	store   Store
	actorID int
}

var _ ConversationAccess = (*ConversationSession)(nil)

func (s *ConversationSession) actor(ctx context.Context) (User, error) {
	return ResolveActor(ctx, s.store, s.actorID)
}

// StartConversation always creates a new conversation with the named member,
// with body as its first message.
func (s *ConversationSession) StartConversation(ctx context.Context, otherUsername, subject, body string) (int, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return 0, err
	}
	other, err := s.store.GetUserByUsername(ctx, otherUsername)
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
	body = strings.TrimSpace(body)
	if body == "" {
		return 0, ErrEmptyConversationMessage
	}
	return s.store.CreateConversation(ctx, subject, body, user.ID, other.ID)
}

func (s *ConversationSession) ListConversations(ctx context.Context) ([]ConversationListing, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return nil, err
	}
	return s.store.ListUserConversations(ctx, user.ID)
}

func (s *ConversationSession) GetConversation(ctx context.Context, conversationID int) (Conversation, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return Conversation{}, err
	}
	return s.store.GetConversation(ctx, user.ID, conversationID)
}

func (s *ConversationSession) SendMessage(ctx context.Context, conversationID int, body string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	conversation, err := s.store.GetConversation(ctx, user.ID, conversationID)
	if err != nil {
		return err
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return ErrEmptyConversationMessage
	}
	return s.store.CreateConversationMessage(ctx, conversation.ID, user.ID, body)
}

func (s *ConversationSession) ListMessages(ctx context.Context, conversationID int) ([]ConversationMessage, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return nil, err
	}
	conversation, err := s.store.GetConversation(ctx, user.ID, conversationID)
	if err != nil {
		return nil, err
	}
	return s.store.ListConversationMessages(ctx, conversation.ID)
}
