package service

import (
	"errors"
	"time"
)

var (
	ErrConversationNotFound = errors.New("conversation not found")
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
