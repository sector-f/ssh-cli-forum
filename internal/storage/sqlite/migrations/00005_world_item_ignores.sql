-- +goose Up
-- A member's private choice to stop seeing what an item's script says. Rows go
-- away with the member or the item (the connection enables foreign keys).
CREATE TABLE world_item_ignores (
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    item_id    INTEGER NOT NULL REFERENCES world_items(id) ON DELETE CASCADE,
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (user_id, item_id)
);
CREATE INDEX world_item_ignores_item_id ON world_item_ignores(item_id);

-- +goose Down
DROP INDEX world_item_ignores_item_id;
DROP TABLE world_item_ignores;
