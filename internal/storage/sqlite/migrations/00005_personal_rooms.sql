-- +goose Up
DROP TABLE world_items;
DROP TABLE world_rooms;

-- A room belongs to one member (owner_id) or, for the commons, to nobody. The commons is
-- always room 1. Rooms are created with their member (see the trigger below).
CREATE TABLE world_rooms (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_id INTEGER UNIQUE REFERENCES users(id),
    description TEXT NOT NULL DEFAULT '',
    open INTEGER NOT NULL DEFAULT 0,           -- 1: anyone may place items
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CHECK ((id = 1) = (owner_id IS NULL))
);
INSERT INTO world_rooms (id, owner_id, description, open) VALUES (1, NULL, 'Everyone is welcome here.', 1);
INSERT INTO world_rooms (owner_id) SELECT id FROM users;

-- +goose StatementBegin
CREATE TRIGGER users_get_a_room AFTER INSERT ON users
BEGIN
    INSERT INTO world_rooms (owner_id) VALUES (NEW.id);
END;
-- +goose StatementEnd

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
CREATE INDEX idx_world_items_room ON world_items(room_id, name COLLATE NOCASE);

-- +goose Down
DROP TRIGGER users_get_a_room;
DROP TABLE world_items;
DROP TABLE world_rooms;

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
CREATE INDEX idx_world_items_room ON world_items(room_id, name COLLATE NOCASE);
