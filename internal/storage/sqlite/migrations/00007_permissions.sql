-- +goose Up
CREATE TABLE permission_rules (
    object_type TEXT    NOT NULL,          -- 'room' | 'board' | 'topic'
    object_id   INTEGER NOT NULL,
    permission  TEXT    NOT NULL,          -- 'enter' | 'place' | 'post'
    base        TEXT    NOT NULL,          -- 'everyone' | 'nobody'
    PRIMARY KEY (object_type, object_id, permission)
);

CREATE TABLE permission_exceptions (
    object_type TEXT    NOT NULL,
    object_id   INTEGER NOT NULL,
    permission  TEXT    NOT NULL,
    user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    PRIMARY KEY (object_type, object_id, permission, user_id)
);

-- +goose Down
DROP TABLE permission_exceptions;
DROP TABLE permission_rules;
