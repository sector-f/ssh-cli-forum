-- +goose Up
-- The verbs a script declared when it was saved, as a JSON array of names, so
-- `verbs`, `look` and `use` need not start the script to answer. NULL means "not
-- known yet" (rows that predate this migration, filled in the first time the
-- runtime loads the script); '[]' means known to have none.
ALTER TABLE world_items ADD COLUMN script_verbs TEXT;

-- +goose Down
ALTER TABLE world_items DROP COLUMN script_verbs;
