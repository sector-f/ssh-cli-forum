package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrConversationNotFound     = fmt.Errorf("conversation %w", ErrNotFound)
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
	Unread         bool // a message from the other member that the viewer hasn't read
}

type ConversationMessage struct {
	ID       int
	Author   User
	Body     string
	PostedAt time.Time
}

// The methods below look up each conversation through the member's own
// membership, so they never find other members' conversations. Administrators
// cannot read other members' conversations either.

// StartConversation always creates a new conversation with the named member,
// with body as its first message.
func (s *Session) StartConversation(ctx context.Context, otherUsername, subject, body string) (int, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return 0, err
	}
	other, err := s.forum.store.GetUserByUsername(ctx, otherUsername)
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
	if err := ValidateTitle(subject); err != nil {
		return 0, err
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return 0, ErrEmptyConversationMessage
	}
	if err := validateBody(body); err != nil {
		return 0, err
	}
	id, err := s.forum.store.CreateConversation(ctx, subject, body, user.ID, other.ID)
	if err != nil {
		return 0, err
	}
	s.forum.notify(other.ID, messageNotice(user.Username, id))
	return id, nil
}

// messageNotice is what a member is told when someone writes to them.
func messageNotice(from string, conversationID int) string {
	return fmt.Sprintf("%s sent you a message: /self/messages/%d", from, conversationID)
}

func (s *Session) ListConversations(ctx context.Context) ([]ConversationListing, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return nil, err
	}
	return s.forum.store.ListUserConversations(ctx, user.ID)
}

func (s *Session) Conversation(ctx context.Context, conversationID int) (Conversation, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return Conversation{}, err
	}
	return s.forum.store.GetConversation(ctx, user.ID, conversationID)
}

func (s *Session) SendMessage(ctx context.Context, conversationID int, body string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	conversation, err := s.forum.store.GetConversation(ctx, user.ID, conversationID)
	if err != nil {
		return err
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return ErrEmptyConversationMessage
	}
	if err := validateBody(body); err != nil {
		return err
	}
	other, err := s.forum.store.OtherConversationMember(ctx, conversation.ID, user.ID)
	if err != nil {
		return err
	}
	if err := s.forum.store.CreateConversationMessage(ctx, conversation.ID, user.ID, body); err != nil {
		return err
	}
	s.forum.notify(other, messageNotice(user.Username, conversation.ID))
	return nil
}

// MarkConversationRead records that the actor has read every message in the
// conversation so far.
func (s *Session) MarkConversationRead(ctx context.Context, conversationID int) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	conversation, err := s.forum.store.GetConversation(ctx, user.ID, conversationID)
	if err != nil {
		return err
	}
	return s.forum.store.MarkConversationRead(ctx, user.ID, conversation.ID)
}

func (s *Session) ListMessages(ctx context.Context, conversationID int) ([]ConversationMessage, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return nil, err
	}
	conversation, err := s.forum.store.GetConversation(ctx, user.ID, conversationID)
	if err != nil {
		return nil, err
	}
	return s.forum.store.ListConversationMessages(ctx, conversation.ID)
}
