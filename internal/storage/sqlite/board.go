package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func (s *Store) CreateBoard(ctx context.Context, slug, name, description string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO boards (slug, name, description, status, created_at)
		VALUES (?, ?, ?, 'active', ?)`, slug, name, description, nowText())
	return err
}

func (s *Store) ListBoards(ctx context.Context) ([]service.BoardListing, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, slug, name, description, status FROM boards ORDER BY name COLLATE NOCASE")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var boards []service.BoardListing
	for rows.Next() {
		var b service.BoardListing
		if err := rows.Scan(&b.ID, &b.Slug, &b.Name, &b.Description, &b.Status); err != nil {
			return nil, err
		}
		boards = append(boards, b)
	}
	return boards, rows.Err()
}

func (s *Store) GetBoardByID(ctx context.Context, id int) (service.Board, error) {
	return s.getBoard(ctx, "id", id)
}

func (s *Store) GetBoardBySlug(ctx context.Context, slug string) (service.Board, error) {
	return s.getBoard(ctx, "slug", slug)
}

func (s *Store) getBoard(ctx context.Context, column string, value interface{}) (service.Board, error) {
	if column != "id" && column != "slug" {
		return service.Board{}, errors.New("invalid board lookup")
	}
	var b service.Board
	err := s.db.QueryRowContext(ctx, fmt.Sprintf("SELECT id, slug, name, description, status FROM boards WHERE %s = ?", column), value).
		Scan(&b.ID, &b.Slug, &b.Name, &b.Description, &b.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return service.Board{}, service.ErrBoardNotFound
	}
	if err != nil {
		return service.Board{}, err
	}
	return b, nil
}

func (s *Store) SetBoardStatus(ctx context.Context, slug, status string) error {
	res, err := s.db.ExecContext(ctx, "UPDATE boards SET status = ? WHERE slug = ?", status, slug)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return service.ErrBoardNotFound
	}
	return err
}
