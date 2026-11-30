package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// CreateConversation inserts a conversation between two users and gives each of
// them the next display ID in their own numbering.
func (s *Store) CreateConversation(ctx context.Context, subject string, startedBy, user1ID, user2ID int) (conversationID, display1, display2 int, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, 0, err
	}
	defer tx.Rollback()
	now := nowText()
	res, err := tx.ExecContext(ctx, `INSERT INTO conversations (subject, started_by, created_at, last_activity_at)
		VALUES (?, ?, ?, ?)`, subject, startedBy, now, now)
	if err != nil {
		return 0, 0, 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, 0, 0, err
	}
	displays := [2]int{}
	for i, userID := range [2]int{user1ID, user2ID} {
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(display_id), 0) + 1 FROM conversation_members WHERE user_id = ?", userID).Scan(&displays[i]); err != nil {
			return 0, 0, 0, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO conversation_members (conversation_id, user_id, display_id, joined_at)
			VALUES (?, ?, ?, ?)`, id, userID, displays[i], now); err != nil {
			return 0, 0, 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, 0, err
	}
	return int(id), displays[0], displays[1], nil
}

const conversationListingSelect = `SELECT m.display_id, c.subject, o.username, c.last_activity_at,
	(SELECT COUNT(*) FROM conversation_messages cm WHERE cm.conversation_id = c.id AND cm.deleted_at IS NULL)
	FROM conversation_members m
	JOIN conversations c ON c.id = m.conversation_id
	JOIN conversation_members om ON om.conversation_id = c.id AND om.user_id <> m.user_id
	JOIN users o ON o.id = om.user_id
	WHERE m.user_id = ?`

const conversationListingOrder = " ORDER BY c.last_activity_at DESC, c.id DESC"

func (s *Store) ListUserConversations(ctx context.Context, userID int) ([]service.ConversationListing, error) {
	return s.queryConversationListings(ctx, conversationListingSelect+conversationListingOrder, userID)
}

func (s *Store) ListUserConversationsWith(ctx context.Context, userID, otherUserID int) ([]service.ConversationListing, error) {
	return s.queryConversationListings(ctx, conversationListingSelect+" AND om.user_id = ?"+conversationListingOrder, userID, otherUserID)
}

func (s *Store) queryConversationListings(ctx context.Context, query string, args ...any) ([]service.ConversationListing, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var listings []service.ConversationListing
	for rows.Next() {
		var l service.ConversationListing
		var activity sql.NullString
		if err := rows.Scan(&l.DisplayID, &l.Subject, &l.OtherUsername, &activity, &l.MessageCount); err != nil {
			return nil, err
		}
		l.LastActivityAt = parseTime(activity.String)
		listings = append(listings, l)
	}
	return listings, rows.Err()
}

// GetConversationByDisplayID finds a conversation by the given member's own
// numbering. A conversation the user is not a member of is not found.
func (s *Store) GetConversationByDisplayID(ctx context.Context, userID, displayID int) (service.Conversation, error) {
	var c service.Conversation
	var created, activity sql.NullString
	var starter userScan
	dest := []any{&c.ID, &c.DisplayID, &c.Subject, &created, &activity}
	dest = append(dest, starter.dest(&c.StartedBy)...)
	err := s.db.QueryRowContext(ctx, `SELECT c.id, m.display_id, c.subject, c.created_at, c.last_activity_at, `+userColumns+`
		FROM conversation_members m
		JOIN conversations c ON c.id = m.conversation_id
		JOIN users u ON u.id = c.started_by
		WHERE m.user_id = ? AND m.display_id = ?`, userID, displayID).Scan(dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return service.Conversation{}, service.ErrConversationNotFound
	}
	if err != nil {
		return service.Conversation{}, err
	}
	c.CreatedAt, c.LastActivityAt = parseTime(created.String), parseTime(activity.String)
	starter.finish(&c.StartedBy)
	return c, nil
}

func (s *Store) CreateConversationMessage(ctx context.Context, conversationID, authorID int, body string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := nowText()
	if _, err := tx.ExecContext(ctx, "INSERT INTO conversation_messages (conversation_id, author_id, body, posted_at) VALUES (?, ?, ?, ?)", conversationID, authorID, body, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE conversations SET last_activity_at = ? WHERE id = ?", now, conversationID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ListConversationMessages(ctx context.Context, conversationID, page, pageSize int) ([]service.ConversationMessage, int, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 10
	}
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM conversation_messages WHERE conversation_id = ? AND deleted_at IS NULL", conversationID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT cm.id, cm.body, cm.posted_at, `+userColumns+`
		FROM conversation_messages cm JOIN users u ON u.id = cm.author_id
		WHERE cm.conversation_id = ? AND cm.deleted_at IS NULL
		ORDER BY cm.posted_at ASC, cm.id ASC LIMIT ? OFFSET ?`, conversationID, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var messages []service.ConversationMessage
	for rows.Next() {
		var m service.ConversationMessage
		var posted sql.NullString
		var author userScan
		if err := rows.Scan(append([]any{&m.ID, &m.Body, &posted}, author.dest(&m.Author)...)...); err != nil {
			return nil, 0, err
		}
		m.PostedAt = parseTime(posted.String)
		author.finish(&m.Author)
		messages = append(messages, m)
	}
	return messages, total, rows.Err()
}
