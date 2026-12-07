package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func (s *Store) CreateBoard(ctx context.Context, slug, name, description string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO boards (slug, name, description, status, created_at)
		VALUES (?, ?, ?, 'active', ?)`, slug, name, description, now())
	return err
}

const boardSelect = "SELECT id, slug, name, description, status FROM boards"

func (s *Store) ListBoards(ctx context.Context) ([]service.Board, error) {
	rows, err := s.db.QueryContext(ctx, boardSelect+" ORDER BY name COLLATE NOCASE")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var boards []service.Board
	for rows.Next() {
		board, err := scanBoard(rows)
		if err != nil {
			return nil, err
		}
		boards = append(boards, board)
	}
	return boards, rows.Err()
}

func (s *Store) GetBoardByID(ctx context.Context, id int) (service.Board, error) {
	return scanBoard(s.db.QueryRowContext(ctx, boardSelect+" WHERE id = ?", id))
}

func (s *Store) GetBoardBySlug(ctx context.Context, slug string) (service.Board, error) {
	return scanBoard(s.db.QueryRowContext(ctx, boardSelect+" WHERE slug = ?", slug))
}

func scanBoard(row rowScanner) (service.Board, error) {
	var board service.Board
	err := row.Scan(&board.ID, &board.Slug, &board.Name, &board.Description, &board.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return service.Board{}, service.ErrBoardNotFound
	}
	if err != nil {
		return service.Board{}, err
	}
	return board, nil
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
