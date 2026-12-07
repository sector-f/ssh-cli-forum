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
		WHERE r.thread_id = ? AND r.deleted_at IS NULL
		ORDER BY r.id ASC`, threadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var replies []service.Reply
	for rows.Next() {
		reply, err := scanReply(rows)
		if err != nil {
			return nil, err
		}
		replies = append(replies, reply)
	}
	return replies, rows.Err()
}

func (s *Store) DeleteReply(ctx context.Context, id int) error {
	res, err := s.db.ExecContext(ctx, "UPDATE replies SET deleted_at = ? WHERE id = ? AND deleted_at IS NULL", now(), id)
	if err != nil {
		return err
	}
	changed, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if changed == 0 {
		return service.ErrReplyNotFound
	}
	return nil
}

func (s *Store) GetReplyByID(ctx context.Context, id int) (service.Reply, error) {
	return scanReply(s.db.QueryRowContext(ctx, replySelect+" WHERE r.id = ? AND r.deleted_at IS NULL", id))
}

const replySelect = `SELECT r.id, r.thread_id, r.body, r.created_at, ` + userColumns + `
	FROM replies r JOIN users u ON u.id = r.author_id`

func scanReply(row rowScanner) (service.Reply, error) {
	var reply service.Reply
	var posted sql.NullInt64
	var author userScan
	dest := append([]any{&reply.ID, &reply.ThreadID, &reply.Body, &posted}, author.dest(&reply.Author)...)
	if err := row.Scan(dest...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return service.Reply{}, service.ErrReplyNotFound
		}
		return service.Reply{}, err
	}
	reply.PostedAt = fromUnix(posted)
	author.finish(&reply.Author)
	return reply, nil
}
