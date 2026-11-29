-- +goose Up
CREATE TABLE world_rooms (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    slug TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    owner_id INTEGER NOT NULL,
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (owner_id) REFERENCES users(id)
);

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

CREATE TABLE world_items (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    room_id INTEGER NOT NULL,
    slug TEXT NOT NULL,
    name TEXT NOT NULL,
    description TEXT NOT NULL,
    created_by INTEGER NOT NULL,
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (room_id, slug),
    FOREIGN KEY (room_id) REFERENCES world_rooms(id) ON DELETE CASCADE,
    FOREIGN KEY (created_by) REFERENCES users(id)
);

CREATE INDEX idx_world_rooms_name ON world_rooms(name COLLATE NOCASE);
CREATE INDEX idx_world_doors_room ON world_doors(room_id, name COLLATE NOCASE);
CREATE INDEX idx_world_items_room ON world_items(room_id, name COLLATE NOCASE);

-- +goose Down
DROP TABLE world_items;
DROP TABLE world_doors;
DROP TABLE world_rooms;
