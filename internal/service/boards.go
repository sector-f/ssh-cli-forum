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

func (m *BoardManager) CreateBoard(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return ErrEmptyBoardName
	}
	return m.CreateBoardWithDetails(ctx, Slugify(name), name, "", 0, 0)
}

func (m *BoardManager) CreateBoardWithDetails(ctx context.Context, slug, name, description string, sortOrder, createdBy int) error {
	slug = Slugify(slug)
	name = strings.TrimSpace(name)
	if slug == "" {
		return ErrInvalidBoardSlug
	}
	if name == "" {
		return ErrEmptyBoardName
	}
	return m.boards.CreateBoardWithDetails(ctx, slug, name, description, sortOrder, createdBy)
}

func (m *BoardManager) SetBoardStatus(ctx context.Context, slug, status string) error {
	if status != BoardActive && status != BoardReadOnly && status != BoardArchived {
		return ErrInvalidBoardStatus
	}
	return m.boards.SetBoardStatus(ctx, slug, status)
}
