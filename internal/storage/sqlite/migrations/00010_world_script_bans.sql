-- +goose Up
-- Members whose scripting an administrator has suspended: a deny list, so new
-- members can script at once. A ban stops them enabling scripts; it goes with the
-- member (ON DELETE CASCADE) and is kept when the administrator who set it goes
-- only as long as that account exists (banned_by has no cascade).
CREATE TABLE world_script_bans (
    user_id    INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    banned_by  INTEGER NOT NULL REFERENCES users(id),
    reason     TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

-- +goose Down
DROP TABLE world_script_bans;
