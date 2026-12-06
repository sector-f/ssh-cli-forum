package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func (s *Store) CreateReply(ctx context.Context, threadID, authorID int, body string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	at := now()
	if _, err := tx.ExecContext(ctx, "INSERT INTO replies (thread_id, author_id, body, created_at) VALUES (?, ?, ?, ?)", threadID, authorID, body, at); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE threads SET last_activity_at = ? WHERE id = ?", at, threadID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ListReplies(ctx context.Context, threadID int) ([]service.Reply, error) {
	rows, err := s.db.QueryContext(ctx, replySelect+`
		WHERE c.thread_id = ? AND c.deleted_at IS NULL
		ORDER BY c.id ASC`, threadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var replies []service.Reply
	for rows.Next() {
		c, err := scanReply(rows)
		if err != nil {
			return nil, err
		}
		replies = append(replies, c)
	}
	return replies, rows.Err()
}

func (s *Store) DeleteReply(ctx context.Context, id int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var threadID int
	err = tx.QueryRowContext(ctx, "SELECT thread_id FROM replies WHERE id = ? AND deleted_at IS NULL", id).Scan(&threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return service.ErrReplyNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE replies SET deleted_at = ? WHERE id = ?", now(), id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE threads SET last_activity_at = ? WHERE id = ?", now(), threadID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) GetReplyByID(ctx context.Context, id int) (service.Reply, error) {
	return scanReply(s.db.QueryRowContext(ctx, replySelect+" WHERE c.id = ? AND c.deleted_at IS NULL", id))
}

const replySelect = `SELECT c.id, c.thread_id, c.body, c.created_at, ` + userColumns + `
	FROM replies c JOIN users u ON u.id = c.author_id`

func scanReply(row rowScanner) (service.Reply, error) {
	var c service.Reply
	var posted sql.NullInt64
	var author userScan
	dest := append([]any{&c.ID, &c.ThreadID, &c.Body, &posted}, author.dest(&c.Author)...)
	if err := row.Scan(dest...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return service.Reply{}, service.ErrReplyNotFound
		}
		return service.Reply{}, err
	}
	c.PostedAt = fromUnix(posted)
	author.finish(&c.Author)
	return c, nil
}
