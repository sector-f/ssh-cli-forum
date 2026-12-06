package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

const roomSelect = `SELECT r.id, r.owner_id, u.username, r.description, r.created_at
	FROM rooms r LEFT JOIN users u ON u.id = r.owner_id`

func (s *Store) GetUserRoom(ctx context.Context, username string) (service.Room, error) {
	room, err := scanRoom(s.db.QueryRowContext(ctx, roomSelect+" WHERE u.username = ? COLLATE NOCASE", username))
	if errors.Is(err, sql.ErrNoRows) {
		return service.Room{}, service.ErrRoomNotFound
	}
	return room, err
}

func (s *Store) GetRoomByID(ctx context.Context, id int) (service.Room, error) {
	room, err := scanRoom(s.db.QueryRowContext(ctx, roomSelect+" WHERE r.id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return service.Room{}, service.ErrRoomNotFound
	}
	return room, err
}

func scanRoom(row rowScanner) (service.Room, error) {
	var room service.Room
	var ownerID sql.NullInt64
	var owner sql.NullString
	var created sql.NullInt64
	err := row.Scan(&room.ID, &ownerID, &owner, &room.Description, &created)
	if err != nil {
		return service.Room{}, err
	}
	room.OwnerID, room.Owner = int(ownerID.Int64), owner.String
	room.CreatedAt = fromUnix(created)
	return room, nil
}

func (s *Store) UpdateRoomDescription(ctx context.Context, roomID int, description string) error {
	result, err := s.db.ExecContext(ctx, "UPDATE rooms SET description = ? WHERE id = ?", description, roomID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err == nil && n == 0 {
		return service.ErrRoomNotFound
	}
	return err
}

func (s *Store) CreateItem(ctx context.Context, roomID, creatorID int, name, slug, description string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO items (room_id, slug, name, description, created_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`, roomID, slug, name, description, creatorID, now())
	if isUniqueConstraint(err) {
		return service.ErrItemExists
	}
	return err
}

const itemSelect = `SELECT i.id, i.room_id, i.slug, i.name, i.description, i.created_by, u.username, i.created_at
	FROM items i JOIN users u ON u.id = i.created_by`

func (s *Store) ListItems(ctx context.Context, roomID int) ([]service.Item, error) {
	rows, err := s.db.QueryContext(ctx, itemSelect+" WHERE i.room_id = ? ORDER BY i.name COLLATE NOCASE", roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []service.Item
	for rows.Next() {
		item, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) GetItemBySlug(ctx context.Context, roomID int, slug string) (service.Item, error) {
	item, err := scanItem(s.db.QueryRowContext(ctx, itemSelect+" WHERE i.room_id = ? AND i.slug = ? COLLATE NOCASE", roomID, slug))
	if errors.Is(err, sql.ErrNoRows) {
		return service.Item{}, service.ErrItemNotFound
	}
	return item, err
}

func scanItem(row rowScanner) (service.Item, error) {
	var item service.Item
	var created sql.NullInt64
	err := row.Scan(&item.ID, &item.RoomID, &item.Slug, &item.Name, &item.Description, &item.CreatorID, &item.Creator, &created)
	if err != nil {
		return service.Item{}, err
	}
	item.CreatedAt = fromUnix(created)
	return item, nil
}

func (s *Store) DeleteItem(ctx context.Context, roomID int, slug string) error {
	result, err := s.db.ExecContext(ctx, "DELETE FROM items WHERE room_id = ? AND slug = ?", roomID, slug)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err == nil && n == 0 {
		return service.ErrItemNotFound
	}
	return err
}
