-- +goose Up
-- Item placement is now decided by the room's 'place' rule, which replaces
-- world_rooms.open. The column stays, unused.
INSERT OR REPLACE INTO permission_rules (object_type, object_id, permission, base)
SELECT 'room', id, 'place', 'nobody' FROM world_rooms WHERE open = 0;

-- No rule means everyone, but a new member's room starts closed to other
-- people's items, as it did when open defaulted to 0.
-- +goose StatementBegin
CREATE TRIGGER new_rooms_are_closed_to_items AFTER INSERT ON world_rooms
BEGIN
    INSERT OR REPLACE INTO permission_rules (object_type, object_id, permission, base)
    VALUES ('room', NEW.id, 'place', 'nobody');
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER new_rooms_are_closed_to_items;
DELETE FROM permission_rules WHERE object_type = 'room' AND permission = 'place';
