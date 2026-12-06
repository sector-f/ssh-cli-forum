package service

import (
	"context"
	"strings"
)

// BoardManager provides board-administration use cases over the persistence
// contract. It keeps normalization and validation out of the SQLite store.
type BoardManager struct {
	boards BoardAdminStore
}

func NewBoardManager(boards BoardAdminStore) *BoardManager {
	return &BoardManager{boards: boards}
}

func (m *BoardManager) CreateBoard(ctx context.Context, slug, name, description string) error {
	slug = Slugify(slug)
	name = strings.TrimSpace(name)
	if slug == "" {
		return ErrInvalidBoardSlug
	}
	if name == "" {
		return ErrEmptyBoardName
	}
	return m.boards.CreateBoard(ctx, slug, name, description)
}

func (m *BoardManager) SetBoardStatus(ctx context.Context, slug, status string) error {
	if status != BoardActive && status != BoardArchived {
		return ErrInvalidBoardStatus
	}
	return m.boards.SetBoardStatus(ctx, slug, status)
}
