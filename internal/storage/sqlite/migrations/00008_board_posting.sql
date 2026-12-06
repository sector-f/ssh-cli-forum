-- +goose Up
-- Posting is now decided by the board's 'post' rule, so carry the meaning of the
-- old read_only status over to it.
INSERT OR REPLACE INTO permission_rules (object_type, object_id, permission, base)
SELECT 'board', id, 'post', 'nobody' FROM boards WHERE status = 'read_only';

-- +goose Down
DELETE FROM permission_rules WHERE object_type = 'board' AND permission = 'post';
