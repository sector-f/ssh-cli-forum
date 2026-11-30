-- +goose Up
-- Messages to a member about their scripts (a script was switched off). A notice
-- is unread (read_at NULL) until it has been shown to the member, either live or
-- when their next session starts. They go with the member (ON DELETE CASCADE).
CREATE TABLE world_script_notices (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    text       TEXT NOT NULL,
    created_at TEXT NOT NULL,
    read_at    TEXT
);
CREATE INDEX world_script_notices_user_unread ON world_script_notices(user_id, read_at);

-- +goose Down
DROP INDEX world_script_notices_user_unread;
DROP TABLE world_script_notices;
