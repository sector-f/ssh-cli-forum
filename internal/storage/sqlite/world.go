package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

const worldRoomSelect = `SELECT r.id, r.slug, r.name, r.description, r.owner_id, u.username, r.created_at, r.script, r.script_enabled,
	r.script_author_id, COALESCE(sa.username, ''), r.script_updated_at, r.script_disabled_reason, r.script_policy
	FROM world_rooms r JOIN users u ON u.id = r.owner_id LEFT JOIN users sa ON sa.id = r.script_author_id`

func (s *Store) CreateWorldRoom(ctx context.Context, slug, name, description string, ownerID int) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO world_rooms (slug, name, description, owner_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)`, slug, name, description, ownerID, nowText(), nowText())
	if isUniqueConstraint(err) {
		return service.ErrRoomExists
	}
	return err
}

func (s *Store) ListWorldRooms(ctx context.Context) ([]service.WorldRoom, error) {
	rows, err := s.db.QueryContext(ctx, worldRoomSelect+" ORDER BY r.name COLLATE NOCASE")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rooms []service.WorldRoom
	for rows.Next() {
		room, err := scanWorldRoom(rows)
		if err != nil {
			return nil, err
		}
		rooms = append(rooms, room)
	}
	return rooms, rows.Err()
}

func (s *Store) GetWorldRoomBySlug(ctx context.Context, slug string) (service.WorldRoom, error) {
	room, err := scanWorldRoom(s.db.QueryRowContext(ctx, worldRoomSelect+" WHERE r.slug = ? COLLATE NOCASE", slug))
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
	var created, scriptUpdated string
	var scriptEnabled int
	err := row.Scan(&room.ID, &room.Slug, &room.Name, &room.Description, &room.OwnerID, &room.Owner, &created, &room.Script, &scriptEnabled,
		&room.ScriptAuthorID, &room.ScriptAuthor, &scriptUpdated, &room.ScriptDisabledReason, &room.ScriptPolicy)
	if err != nil {
		return service.WorldRoom{}, err
	}
	room.ScriptEnabled = scriptEnabled != 0
	room.ScriptUpdatedAt = parseTime(scriptUpdated)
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

// SetWorldRoomScriptPolicy sets a room's script policy. The CHECK constraint
// refuses anything but open, owner and off.
func (s *Store) SetWorldRoomScriptPolicy(ctx context.Context, roomID int, policy string) error {
	res, err := s.db.ExecContext(ctx, "UPDATE world_rooms SET script_policy = ?, updated_at = ? WHERE id = ?", policy, nowText(), roomID)
	return rowsAffectedOrNotFound(res, err, service.ErrRoomNotFound)
}

func (s *Store) CreateWorldDoorPair(ctx context.Context, roomID, targetRoomID int, name, slug, returnName, returnSlug string, createdBy int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := nowText()
	if _, err := tx.ExecContext(ctx, `INSERT INTO world_doors (room_id, target_room_id, slug, name, created_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`, roomID, targetRoomID, slug, name, createdBy, now); err != nil {
		if isUniqueConstraint(err) {
			return service.ErrDoorExists
		}
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO world_doors (room_id, target_room_id, slug, name, created_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`, targetRoomID, roomID, returnSlug, returnName, createdBy, now); err != nil {
		if isUniqueConstraint(err) {
			return service.ErrDoorExists
		}
		return err
	}
	return tx.Commit()
}

const worldDoorSelect = `SELECT d.id, d.room_id, d.target_room_id, d.slug, d.name, target.slug, target.name
	FROM world_doors d JOIN world_rooms target ON target.id = d.target_room_id`

func (s *Store) ListWorldDoors(ctx context.Context, roomID int) ([]service.WorldDoor, error) {
	rows, err := s.db.QueryContext(ctx, worldDoorSelect+" WHERE d.room_id = ? ORDER BY d.name COLLATE NOCASE", roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var doors []service.WorldDoor
	for rows.Next() {
		var door service.WorldDoor
		if err := rows.Scan(&door.ID, &door.RoomID, &door.TargetRoomID, &door.Slug, &door.Name, &door.TargetRoomSlug, &door.TargetRoomName); err != nil {
			return nil, err
		}
		doors = append(doors, door)
	}
	return doors, rows.Err()
}

func (s *Store) GetWorldDoorBySlug(ctx context.Context, roomID int, slug string) (service.WorldDoor, error) {
	var door service.WorldDoor
	err := s.db.QueryRowContext(ctx, worldDoorSelect+" WHERE d.room_id = ? AND d.slug = ? COLLATE NOCASE", roomID, slug).
		Scan(&door.ID, &door.RoomID, &door.TargetRoomID, &door.Slug, &door.Name, &door.TargetRoomSlug, &door.TargetRoomName)
	if errors.Is(err, sql.ErrNoRows) {
		return service.WorldDoor{}, service.ErrDoorNotFound
	}
	return door, err
}

func (s *Store) CreateWorldItem(ctx context.Context, roomID, creatorID int, name, slug, description string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO world_items (room_id, slug, name, description, created_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`, roomID, slug, name, description, creatorID, nowText())
	if isUniqueConstraint(err) {
		return service.ErrItemExists
	}
	return err
}

const worldItemSelect = `SELECT i.id, i.room_id, i.slug, i.name, i.description, i.created_by, u.username, i.created_at, i.script, i.script_enabled,
	i.script_author_id, COALESCE(sa.username, ''), i.script_updated_at, i.script_disabled_reason, i.script_verbs
	FROM world_items i JOIN users u ON u.id = i.created_by LEFT JOIN users sa ON sa.id = i.script_author_id`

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
	var created, scriptUpdated string
	var scriptEnabled int
	var verbs sql.NullString
	err := row.Scan(&item.ID, &item.RoomID, &item.Slug, &item.Name, &item.Description, &item.CreatorID, &item.Creator, &created, &item.Script, &scriptEnabled,
		&item.ScriptAuthorID, &item.ScriptAuthor, &scriptUpdated, &item.ScriptDisabledReason, &verbs)
	if err != nil {
		return service.WorldItem{}, err
	}
	// script_verbs is NULL for an item that never had a script: no verbs.
	if verbs.Valid {
		if err := json.Unmarshal([]byte(verbs.String), &item.Verbs); err != nil {
			return service.WorldItem{}, fmt.Errorf("item %d: stored verbs: %w", item.ID, err)
		}
	}
	item.ScriptEnabled = scriptEnabled != 0
	item.ScriptUpdatedAt = parseTime(scriptUpdated)
	item.CreatedAt = parseTime(created)
	return item, nil
}

func (s *Store) DeleteWorldItem(ctx context.Context, roomID int, slug string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var itemID int
	err = tx.QueryRowContext(ctx, "SELECT id FROM world_items WHERE room_id = ? AND slug = ?", roomID, slug).Scan(&itemID)
	if errors.Is(err, sql.ErrNoRows) {
		return service.ErrItemNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM world_items WHERE id = ?", itemID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM world_object_state WHERE owner_kind = ? AND owner_id = ?", service.WorldOwnerItem, itemID); err != nil {
		return err
	}
	return tx.Commit()
}

// AddWorldItemIgnore records that userID ignores itemID. Doing it twice is fine.
func (s *Store) AddWorldItemIgnore(ctx context.Context, userID, itemID int) error {
	_, err := s.db.ExecContext(ctx, "INSERT OR IGNORE INTO world_item_ignores (user_id, item_id, created_at) VALUES (?, ?, ?)",
		userID, itemID, nowText())
	return err
}

// RemoveWorldItemIgnore undoes AddWorldItemIgnore and reports whether a row was
// deleted. Removing an ignore that is not there is not an error: it returns
// false.
func (s *Store) RemoveWorldItemIgnore(ctx context.Context, userID, itemID int) (bool, error) {
	res, err := s.db.ExecContext(ctx, "DELETE FROM world_item_ignores WHERE user_id = ? AND item_id = ?", userID, itemID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// ListWorldItemIgnores returns the IDs of every item userID ignores, in any room.
func (s *Store) ListWorldItemIgnores(ctx context.Context, userID int) ([]int, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT item_id FROM world_item_ignores WHERE user_id = ? ORDER BY item_id", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ListIgnoredWorldItems returns the items in roomID that userID ignores.
func (s *Store) ListIgnoredWorldItems(ctx context.Context, userID, roomID int) ([]service.WorldItem, error) {
	rows, err := s.db.QueryContext(ctx, worldItemSelect+
		" JOIN world_item_ignores g ON g.item_id = i.id WHERE g.user_id = ? AND i.room_id = ? ORDER BY i.name COLLATE NOCASE", userID, roomID)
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

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func rowsAffectedOrNotFound(res sql.Result, err error, notFound error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return notFound
	}
	return nil
}

// errScriptWithoutAuthor is returned when a non-empty script is saved with no
// author. The service always names the saving member, so this is a programming
// mistake, not something a member can cause.
var errScriptWithoutAuthor = errors.New("sqlite: a non-empty script must be saved with an author")

// scriptWriteSQL is the SET clause shared by item and room script saves. Enabling
// records the author and time and clears the reason; disabling only records the
// reason, so the previous author and time stay. A non-empty script that has no
// author yet (first saved while disabled) takes the saving member as its author
// either way, so every non-empty script has one.
const scriptWriteSQL = `script = ?, script_enabled = ?,
	script_author_id = CASE WHEN ? OR (script_author_id = 0 AND ? <> '') THEN ? ELSE script_author_id END,
	script_updated_at = CASE WHEN ? OR (script_author_id = 0 AND ? <> '') THEN ? ELSE script_updated_at END,
	script_disabled_reason = CASE WHEN ? THEN '' ELSE ? END`

func scriptWriteArgs(w service.ScriptWrite) ([]any, error) {
	if w.Source != "" && w.AuthorID <= 0 {
		return nil, errScriptWithoutAuthor
	}
	enabled := boolToInt(w.Enabled)
	return []any{w.Source, enabled, enabled, w.Source, w.AuthorID, enabled, w.Source, nowText(), enabled, w.Reason}, nil
}

func (s *Store) SetWorldRoomScript(ctx context.Context, roomID int, w service.ScriptWrite) error {
	args, err := scriptWriteArgs(w)
	if err != nil {
		return err
	}
	args = append(args, nowText(), roomID)
	res, err := s.db.ExecContext(ctx, "UPDATE world_rooms SET "+scriptWriteSQL+", updated_at = ? WHERE id = ?", args...)
	return rowsAffectedOrNotFound(res, err, service.ErrRoomNotFound)
}

func (s *Store) SetWorldItemScript(ctx context.Context, roomID int, slug string, w service.ScriptWrite) error {
	args, err := scriptWriteArgs(w)
	if err != nil {
		return err
	}
	args = append(args, encodeVerbs(w.Verbs), roomID, slug)
	res, err := s.db.ExecContext(ctx, "UPDATE world_items SET "+scriptWriteSQL+", script_verbs = ? WHERE room_id = ? AND slug = ?", args...)
	return rowsAffectedOrNotFound(res, err, service.ErrItemNotFound)
}

// encodeVerbs is the JSON array stored in script_verbs; no verbs is "[]".
func encodeVerbs(verbs []string) string {
	if len(verbs) == 0 {
		return "[]"
	}
	data, err := json.Marshal(verbs)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// CountRunnableWorldItemScripts expresses service.ScriptMayRun in SQL: every
// enabled script under "open" (or any policy that is neither "owner" nor "off"),
// those last edited by ownerID under "owner", none under "off". A test checks it
// against ScriptMayRun for a table of cases.
func (s *Store) CountRunnableWorldItemScripts(ctx context.Context, roomID, excludeItemID int, policy string, ownerID int) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM world_items
		WHERE room_id = ? AND id <> ? AND script_enabled = 1 AND script <> ''
		AND CASE ? WHEN 'off' THEN 0 WHEN 'owner' THEN script_author_id = ? ELSE 1 END`,
		roomID, excludeItemID, policy, ownerID).Scan(&n)
	return n, err
}

func (s *Store) CountEnabledWorldItemScriptsByCreator(ctx context.Context, creatorID, excludeItemID int) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM world_items WHERE created_by = ? AND id <> ? AND script_enabled = 1 AND script <> ''",
		creatorID, excludeItemID).Scan(&n)
	return n, err
}

// DisableWorldItemScript clears the enabled flag only while the stored source is
// still source, and reports whether it did. Zero rows affected is not an error: a
// newer version has been saved, or the item is gone.
func (s *Store) DisableWorldItemScript(ctx context.Context, itemID int, source, reason string) (bool, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE world_items SET script_enabled = 0, script_disabled_reason = ? WHERE id = ? AND script = ?", reason, itemID, source)
	return changed(res, err)
}

// DisableWorldRoomScript is DisableWorldItemScript for a room's script.
func (s *Store) DisableWorldRoomScript(ctx context.Context, roomID int, source, reason string) (bool, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE world_rooms SET script_enabled = 0, script_disabled_reason = ? WHERE id = ? AND script = ?", reason, roomID, source)
	return changed(res, err)
}

func changed(res sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Keys of world_settings.
const (
	settingScriptingEnabled = "scripting_enabled"
	settingScriptEpoch      = "script_epoch"
)

// GetWorldScriptControl reads the scripting switch and the control epoch in one
// query. An absent switch means on and an absent epoch means 0.
func (s *Store) GetWorldScriptControl(ctx context.Context) (bool, int64, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT key, value FROM world_settings WHERE key IN (?, ?)", settingScriptingEnabled, settingScriptEpoch)
	if err != nil {
		return true, 0, err
	}
	defer rows.Close()
	enabled, epoch := true, int64(0)
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return true, 0, err
		}
		switch key {
		case settingScriptingEnabled:
			enabled = value != "0"
		case settingScriptEpoch:
			epoch, _ = strconv.ParseInt(value, 10, 64)
		}
	}
	return enabled, epoch, rows.Err()
}

// SetWorldScriptingEnabled sets the server-wide scripting switch.
func (s *Store) SetWorldScriptingEnabled(ctx context.Context, enabled bool) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO world_settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, settingScriptingEnabled, strconv.Itoa(boolToInt(enabled)))
	return err
}

// BumpWorldScriptEpoch increments the control epoch atomically and returns the new
// value. Running servers reload their scripts when they see it change.
func (s *Store) BumpWorldScriptEpoch(ctx context.Context) (int64, error) {
	var value string
	err := s.db.QueryRowContext(ctx, `INSERT INTO world_settings (key, value) VALUES (?, '1')
		ON CONFLICT(key) DO UPDATE SET value = CAST(CAST(value AS INTEGER) + 1 AS TEXT)
		RETURNING value`, settingScriptEpoch).Scan(&value)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(value, 10, 64)
}

// scriptedObjectSelect is the shared projection of ListWorldScriptedObjects and
// ListEnabledWorldScriptsByAuthor: rooms first, then items, each with a path.
const scriptedObjectSelect = `
SELECT 'room' AS kind, r.id AS id, r.slug AS path, r.name AS name, r.name AS room_name, u.username AS owner, r.owner_id AS owner_id,
       COALESCE(sa.username, '') AS author, r.script_author_id AS author_id, r.script_enabled AS enabled,
       length(CAST(r.script AS BLOB)) AS bytes, r.script_updated_at AS updated, r.script_disabled_reason AS reason, r.script_policy AS policy
  FROM world_rooms r JOIN users u ON u.id = r.owner_id LEFT JOIN users sa ON sa.id = r.script_author_id
 WHERE r.script <> ''
UNION ALL
SELECT 'item', i.id, r.slug || '/' || i.slug, i.name, r.name, u.username, i.created_by,
       COALESCE(sa.username, ''), i.script_author_id, i.script_enabled,
       length(CAST(i.script AS BLOB)), i.script_updated_at, i.script_disabled_reason, r.script_policy
  FROM world_items i JOIN world_rooms r ON r.id = i.room_id JOIN users u ON u.id = i.created_by LEFT JOIN users sa ON sa.id = i.script_author_id
 WHERE i.script <> ''`

func (s *Store) queryScriptedObjects(ctx context.Context, where string, args ...any) ([]service.ScriptedObject, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT * FROM ("+scriptedObjectSelect+") "+where+" ORDER BY path", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var objects []service.ScriptedObject
	for rows.Next() {
		var o service.ScriptedObject
		var enabled int
		var updated string
		if err := rows.Scan(&o.Kind, &o.ID, &o.Path, &o.Name, &o.RoomName, &o.Owner, &o.OwnerID, &o.Author, &o.AuthorID,
			&enabled, &o.SourceBytes, &updated, &o.DisabledReason, &o.Policy); err != nil {
			return nil, err
		}
		o.Enabled = enabled != 0
		o.UpdatedAt = parseTime(updated)
		objects = append(objects, o)
	}
	return objects, rows.Err()
}

// ListWorldScriptedObjects lists every room and item that has a script.
func (s *Store) ListWorldScriptedObjects(ctx context.Context) ([]service.ScriptedObject, error) {
	return s.queryScriptedObjects(ctx, "")
}

// ListEnabledWorldScriptsByAuthor lists the enabled scripts userID last edited.
func (s *Store) ListEnabledWorldScriptsByAuthor(ctx context.Context, userID int) ([]service.ScriptedObject, error) {
	return s.queryScriptedObjects(ctx, "WHERE author_id = ? AND enabled = 1", userID)
}

// ForceDisableWorldItemScript switches an item's script off whatever it contains,
// and reports whether it had been on.
func (s *Store) ForceDisableWorldItemScript(ctx context.Context, itemID int, reason string) (bool, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE world_items SET script_enabled = 0, script_disabled_reason = ? WHERE id = ? AND script_enabled = 1", reason, itemID)
	return changed(res, err)
}

// ForceDisableWorldRoomScript is ForceDisableWorldItemScript for a room's script.
func (s *Store) ForceDisableWorldRoomScript(ctx context.Context, roomID int, reason string) (bool, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE world_rooms SET script_enabled = 0, script_disabled_reason = ? WHERE id = ? AND script_enabled = 1", reason, roomID)
	return changed(res, err)
}

// AddWorldScriptBan suspends userID's scripting; banning again updates the
// reason and the administrator.
func (s *Store) AddWorldScriptBan(ctx context.Context, userID, bannedBy int, reason string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO world_script_bans (user_id, banned_by, reason, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET banned_by = excluded.banned_by, reason = excluded.reason`, userID, bannedBy, reason, nowText())
	return err
}

// RemoveWorldScriptBan lifts a suspension and reports whether there was one.
func (s *Store) RemoveWorldScriptBan(ctx context.Context, userID int) (bool, error) {
	res, err := s.db.ExecContext(ctx, "DELETE FROM world_script_bans WHERE user_id = ?", userID)
	return changed(res, err)
}

// GetWorldScriptBan reports whether userID's scripting is suspended, and why.
func (s *Store) GetWorldScriptBan(ctx context.Context, userID int) (string, bool, error) {
	var reason string
	err := s.db.QueryRowContext(ctx, "SELECT reason FROM world_script_bans WHERE user_id = ?", userID).Scan(&reason)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return reason, err == nil, err
}

// ListWorldScriptBans lists the suspended members, oldest suspension first.
func (s *Store) ListWorldScriptBans(ctx context.Context) ([]service.ScriptBan, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT b.user_id, u.username, a.username, b.reason, b.created_at
		FROM world_script_bans b JOIN users u ON u.id = b.user_id JOIN users a ON a.id = b.banned_by
		ORDER BY b.created_at, b.user_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var bans []service.ScriptBan
	for rows.Next() {
		var b service.ScriptBan
		var created string
		if err := rows.Scan(&b.UserID, &b.Username, &b.BannedBy, &b.Reason, &created); err != nil {
			return nil, err
		}
		b.CreatedAt = parseTime(created)
		bans = append(bans, b)
	}
	return bans, rows.Err()
}

// AddWorldScriptNotice stores an unread notice for userID and keeps only the
// member's newest service.MaxScriptNoticesPerUser.
func (s *Store) AddWorldScriptNotice(ctx context.Context, userID int, text string) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, "INSERT INTO world_script_notices (user_id, text, created_at) VALUES (?, ?, ?)", userID, text, nowText())
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM world_script_notices WHERE user_id = ? AND id NOT IN
		(SELECT id FROM world_script_notices WHERE user_id = ? ORDER BY id DESC LIMIT ?)`,
		userID, userID, service.MaxScriptNoticesPerUser); err != nil {
		return 0, err
	}
	return int(id), tx.Commit()
}

func (s *Store) MarkWorldScriptNoticeRead(ctx context.Context, id int) error {
	_, err := s.db.ExecContext(ctx, "UPDATE world_script_notices SET read_at = ? WHERE id = ? AND read_at IS NULL", nowText(), id)
	return err
}

// TakeWorldScriptNotices returns userID's unread notices, oldest first, and marks
// them read, in one transaction so two sessions starting together do not both
// show the same notice.
func (s *Store) TakeWorldScriptNotices(ctx context.Context, userID int) ([]service.ScriptNotice, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT id, text, created_at FROM world_script_notices WHERE user_id = ? AND read_at IS NULL ORDER BY id", userID)
	if err != nil {
		return nil, err
	}
	var notices []service.ScriptNotice
	for rows.Next() {
		var n service.ScriptNotice
		var created string
		if err := rows.Scan(&n.ID, &n.Text, &created); err != nil {
			rows.Close()
			return nil, err
		}
		n.CreatedAt = parseTime(created)
		notices = append(notices, n)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(notices) > 0 {
		if _, err := tx.ExecContext(ctx, "UPDATE world_script_notices SET read_at = ? WHERE user_id = ? AND read_at IS NULL", nowText(), userID); err != nil {
			return nil, err
		}
	}
	return notices, tx.Commit()
}

func (s *Store) GetWorldObjectState(ctx context.Context, ownerKind string, ownerID int, key string) (string, bool, error) {
	var value string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM world_object_state WHERE owner_kind = ? AND owner_id = ? AND key = ?",
		ownerKind, ownerID, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return value, err == nil, err
}

func (s *Store) SetWorldObjectState(ctx context.Context, ownerKind string, ownerID int, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO world_object_state (owner_kind, owner_id, key, value, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(owner_kind, owner_id, key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		ownerKind, ownerID, key, value, nowText())
	return err
}

func (s *Store) CountWorldObjectState(ctx context.Context, ownerKind string, ownerID int) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM world_object_state WHERE owner_kind = ? AND owner_id = ?", ownerKind, ownerID).Scan(&n)
	return n, err
}

var _ service.WorldStore = (*Store)(nil)
