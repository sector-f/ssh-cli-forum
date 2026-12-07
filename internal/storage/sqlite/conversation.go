package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// CreateConversation inserts a conversation, both members and its first message
// in one transaction, and returns the conversation's ID.
func (s *Store) CreateConversation(ctx context.Context, subject, body string, startedBy, otherUserID int) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	at := now()
	res, err := tx.ExecContext(ctx, `INSERT INTO conversations (subject, started_by, created_at, last_activity_at)
		VALUES (?, ?, ?, ?)`, subject, startedBy, at, at)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	for _, userID := range [2]int{startedBy, otherUserID} {
		if _, err := tx.ExecContext(ctx, "INSERT INTO conversation_members (conversation_id, user_id) VALUES (?, ?)", id, userID); err != nil {
			return 0, err
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO conversation_messages (conversation_id, author_id, body, created_at) VALUES (?, ?, ?, ?)",
		id, startedBy, body, at); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int(id), nil
}

func (s *Store) ListUserConversations(ctx context.Context, userID int) ([]service.ConversationListing, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, c.subject, o.username, c.last_activity_at,
		(SELECT COUNT(*) FROM conversation_messages cm WHERE cm.conversation_id = c.id)
		FROM conversation_members m
		JOIN conversations c ON c.id = m.conversation_id
		JOIN conversation_members om ON om.conversation_id = c.id AND om.user_id <> m.user_id
		JOIN users o ON o.id = om.user_id
		WHERE m.user_id = ?
		ORDER BY c.last_activity_at DESC, c.id DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var listings []service.ConversationListing
	for rows.Next() {
		var l service.ConversationListing
		var activity sql.NullInt64
		if err := rows.Scan(&l.ID, &l.Subject, &l.OtherUsername, &activity, &l.MessageCount); err != nil {
			return nil, err
		}
		l.LastActivityAt = fromUnix(activity)
		listings = append(listings, l)
	}
	return listings, rows.Err()
}

// GetConversation finds a conversation by its ID. A conversation the user is not
// a member of is not found.
func (s *Store) GetConversation(ctx context.Context, userID, conversationID int) (service.Conversation, error) {
	var c service.Conversation
	var created, activity sql.NullInt64
	var starter userScan
	dest := []any{&c.ID, &c.Subject, &created, &activity}
	dest = append(dest, starter.dest(&c.StartedBy)...)
	err := s.db.QueryRowContext(ctx, `SELECT c.id, c.subject, c.created_at, c.last_activity_at, `+userColumns+`
		FROM conversation_members m
		JOIN conversations c ON c.id = m.conversation_id
		JOIN users u ON u.id = c.started_by
		WHERE m.user_id = ? AND c.id = ?`, userID, conversationID).Scan(dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return service.Conversation{}, service.ErrConversationNotFound
	}
	if err != nil {
		return service.Conversation{}, err
	}
	c.CreatedAt, c.LastActivityAt = fromUnix(created), fromUnix(activity)
	starter.finish(&c.StartedBy)
	return c, nil
}

func (s *Store) CreateConversationMessage(ctx context.Context, conversationID, authorID int, body string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	at := now()
	if _, err := tx.ExecContext(ctx, "INSERT INTO conversation_messages (conversation_id, author_id, body, created_at) VALUES (?, ?, ?, ?)", conversationID, authorID, body, at); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE conversations SET last_activity_at = ? WHERE id = ?", at, conversationID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ListConversationMessages(ctx context.Context, conversationID int) ([]service.ConversationMessage, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT cm.id, cm.body, cm.created_at, `+userColumns+`
		FROM conversation_messages cm JOIN users u ON u.id = cm.author_id
		WHERE cm.conversation_id = ?
		ORDER BY cm.created_at ASC, cm.id ASC`, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var messages []service.ConversationMessage
	for rows.Next() {
		var m service.ConversationMessage
		var posted sql.NullInt64
		var author userScan
		if err := rows.Scan(append([]any{&m.ID, &m.Body, &posted}, author.dest(&m.Author)...)...); err != nil {
			return nil, err
		}
		m.PostedAt = fromUnix(posted)
		author.finish(&m.Author)
		messages = append(messages, m)
	}
	return messages, rows.Err()
}

// ActivitySince counts what users other than userID did after since.
func (s *Store) ActivitySince(ctx context.Context, userID int, since time.Time) (service.Activity, error) {
	var activity service.Activity
	after := since.Unix()
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM threads
		WHERE deleted_at IS NULL AND author_id <> ? AND created_at > ?`, userID, after).Scan(&activity.Threads)
	if err != nil {
		return service.Activity{}, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM replies r JOIN threads t ON t.id = r.thread_id
		WHERE r.deleted_at IS NULL AND t.deleted_at IS NULL AND r.author_id <> ? AND r.created_at > ?`,
		userID, after).Scan(&activity.Replies)
	if err != nil {
		return service.Activity{}, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT cm.conversation_id) FROM conversation_messages cm
		JOIN conversation_members m ON m.conversation_id = cm.conversation_id AND m.user_id = ?
		WHERE cm.author_id <> ? AND cm.created_at > ?`, userID, userID, after).Scan(&activity.Conversations)
	if err != nil {
		return service.Activity{}, err
	}
	return activity, nil
}
