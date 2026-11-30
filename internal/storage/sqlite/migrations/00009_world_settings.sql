-- +goose Up
-- Server-wide scripting controls that live in the database so that forumctl (a
-- separate process) and the running server see the same thing.
--   scripting_enabled  '1' or '0'; absent means on
--   script_epoch       an integer, absent means 0; anything that changes script
--                      state out of process bumps it, and the runtime reloads
--                      every loaded room when it sees it change
CREATE TABLE world_settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

-- +goose Down
DROP TABLE world_settings;
