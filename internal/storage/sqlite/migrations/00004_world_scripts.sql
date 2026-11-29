-- +goose Up
ALTER TABLE world_rooms ADD COLUMN script TEXT NOT NULL DEFAULT '';
ALTER TABLE world_rooms ADD COLUMN script_enabled INTEGER NOT NULL DEFAULT 0;
ALTER TABLE world_items ADD COLUMN script TEXT NOT NULL DEFAULT '';
ALTER TABLE world_items ADD COLUMN script_enabled INTEGER NOT NULL DEFAULT 0;

CREATE TABLE world_object_state (
    owner_kind TEXT NOT NULL,          -- 'room' or 'item'
    owner_id   INTEGER NOT NULL,       -- world_rooms.id or world_items.id
    key        TEXT NOT NULL,
    value      TEXT NOT NULL,          -- JSON-encoded Lua value
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (owner_kind, owner_id, key)
);

-- +goose Down
DROP TABLE world_object_state;
-- SQLite cannot drop columns portably across the versions we target; leaving the
-- script columns in place on Down is acceptable for this project.
