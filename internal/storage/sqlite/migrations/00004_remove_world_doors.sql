-- +goose Up
DROP INDEX idx_world_doors_room;
DROP TABLE world_doors;

-- +goose Down
CREATE TABLE world_doors (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    room_id INTEGER NOT NULL,
    target_room_id INTEGER NOT NULL,
    slug TEXT NOT NULL,
    name TEXT NOT NULL,
    created_by INTEGER NOT NULL,
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (room_id, slug),
    CHECK (room_id <> target_room_id),
    FOREIGN KEY (room_id) REFERENCES world_rooms(id) ON DELETE CASCADE,
    FOREIGN KEY (target_room_id) REFERENCES world_rooms(id) ON DELETE CASCADE,
    FOREIGN KEY (created_by) REFERENCES users(id)
);
CREATE INDEX idx_world_doors_room ON world_doors(room_id, name COLLATE NOCASE);
