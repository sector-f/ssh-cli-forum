-- +goose Up
-- Who last saved each script, when, and why it is switched off. script_author_id
-- 0 means unknown (rows that predate this migration); it is deliberately not a
-- foreign key so those rows stay valid.
ALTER TABLE world_items ADD COLUMN script_author_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE world_items ADD COLUMN script_updated_at TEXT NOT NULL DEFAULT '';
ALTER TABLE world_items ADD COLUMN script_disabled_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE world_rooms ADD COLUMN script_author_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE world_rooms ADD COLUMN script_updated_at TEXT NOT NULL DEFAULT '';
ALTER TABLE world_rooms ADD COLUMN script_disabled_reason TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE world_rooms DROP COLUMN script_disabled_reason;
ALTER TABLE world_rooms DROP COLUMN script_updated_at;
ALTER TABLE world_rooms DROP COLUMN script_author_id;
ALTER TABLE world_items DROP COLUMN script_disabled_reason;
ALTER TABLE world_items DROP COLUMN script_updated_at;
ALTER TABLE world_items DROP COLUMN script_author_id;
