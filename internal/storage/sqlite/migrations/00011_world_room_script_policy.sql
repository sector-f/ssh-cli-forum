-- +goose Up
-- What scripts a room runs: 'open' (any member's, today's behaviour), 'owner' (only
-- scripts whose last editor is the room's owner) or 'off' (none). The database
-- flags of the scripts themselves are never touched by it, so switching the policy
-- back restores them.
ALTER TABLE world_rooms ADD COLUMN script_policy TEXT NOT NULL DEFAULT 'open'
    CHECK (script_policy IN ('open', 'owner', 'off'));

-- +goose Down
ALTER TABLE world_rooms DROP COLUMN script_policy;
