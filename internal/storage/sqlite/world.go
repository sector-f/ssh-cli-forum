package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

const worldRoomSelect = `SELECT r.id, r.owner_id, u.username, r.description, r.open, r.created_at
	FROM world_rooms r LEFT JOIN users u ON u.id = r.owner_id`

func (s *Store) GetWorldUserRoom(ctx context.Context, username string) (service.WorldRoom, error) {
	room, err := scanWorldRoom(s.db.QueryRowContext(ctx, worldRoomSelect+" WHERE u.username = ? COLLATE NOCASE", username))
	if errors.Is(err, sql.ErrNoRows) {
		return service.WorldRoom{}, service.ErrRoomNotFound
	}
	return room, err
}

func (s *Store) GetWorldRoomByID(ctx context.Context, id int) (service.WorldRoom, error) {
	room, err := scanWorldRoom(s.db.QueryRowContext(ctx, worldRoomSelect+" WHERE r.id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return service.WorldRoom{}, service.ErrRoomNotFound
	}
	return room, err
}

func scanWorldRoom(row rowScanner) (service.WorldRoom, error) {
	var room service.WorldRoom
	var ownerID sql.NullInt64
	var owner sql.NullString
	var created string
	err := row.Scan(&room.ID, &ownerID, &owner, &room.Description, &room.Open, &created)
	if err != nil {
		return service.WorldRoom{}, err
	}
	room.OwnerID, room.Owner = int(ownerID.Int64), owner.String
	room.CreatedAt = parseTime(created)
	return room, nil
}

func (s *Store) UpdateWorldRoomDescription(ctx context.Context, roomID int, description string) error {
	result, err := s.db.ExecContext(ctx, "UPDATE world_rooms SET description = ?, updated_at = ? WHERE id = ?", description, nowText(), roomID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err == nil && n == 0 {
		return service.ErrRoomNotFound
	}
	return err
}

func (s *Store) CreateWorldItem(ctx context.Context, roomID, creatorID int, name, slug, description string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO world_items (room_id, slug, name, description, created_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`, roomID, slug, name, description, creatorID, nowText())
	if isUniqueConstraint(err) {
		return service.ErrItemExists
	}
	return err
}

const worldItemSelect = `SELECT i.id, i.room_id, i.slug, i.name, i.description, i.created_by, u.username, i.created_at
	FROM world_items i JOIN users u ON u.id = i.created_by`

func (s *Store) ListWorldItems(ctx context.Context, roomID int) ([]service.WorldItem, error) {
	rows, err := s.db.QueryContext(ctx, worldItemSelect+" WHERE i.room_id = ? ORDER BY i.name COLLATE NOCASE", roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []service.WorldItem
	for rows.Next() {
		item, err := scanWorldItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) GetWorldItemBySlug(ctx context.Context, roomID int, slug string) (service.WorldItem, error) {
	item, err := scanWorldItem(s.db.QueryRowContext(ctx, worldItemSelect+" WHERE i.room_id = ? AND i.slug = ? COLLATE NOCASE", roomID, slug))
	if errors.Is(err, sql.ErrNoRows) {
		return service.WorldItem{}, service.ErrItemNotFound
	}
	return item, err
}

func scanWorldItem(row rowScanner) (service.WorldItem, error) {
	var item service.WorldItem
	var created string
	err := row.Scan(&item.ID, &item.RoomID, &item.Slug, &item.Name, &item.Description, &item.CreatorID, &item.Creator, &created)
	if err != nil {
		return service.WorldItem{}, err
	}
	item.CreatedAt = parseTime(created)
	return item, nil
}

func (s *Store) DeleteWorldItem(ctx context.Context, roomID int, slug string) error {
	result, err := s.db.ExecContext(ctx, "DELETE FROM world_items WHERE room_id = ? AND slug = ?", roomID, slug)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err == nil && n == 0 {
		return service.ErrItemNotFound
	}
	return err
}

var _ service.WorldStore = (*Store)(nil)
