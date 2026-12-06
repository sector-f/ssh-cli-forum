-- +goose Up
-- Timestamps are TEXT for now; the next commit converts them to INTEGER Unix
-- seconds (UTC). NULL means "never".

CREATE TABLE invites (
    code       TEXT    PRIMARY KEY,
    created_at TEXT    NOT NULL,
    expires_at TEXT    NOT NULL,
    revoked_at TEXT
);

CREATE TABLE users (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    username     TEXT    NOT NULL UNIQUE COLLATE NOCASE,
    pubkey       BLOB    NOT NULL,
    invite_code  TEXT    NOT NULL UNIQUE REFERENCES invites(code),
    role         TEXT    NOT NULL CHECK (role IN ('member', 'admin')),
    status       TEXT    NOT NULL CHECK (status IN ('active', 'suspended')),
    created_at   TEXT    NOT NULL,
    last_seen_at TEXT
);

CREATE TABLE boards (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    slug        TEXT    NOT NULL UNIQUE,
    name        TEXT    NOT NULL UNIQUE,
    description TEXT    NOT NULL DEFAULT '',
    status      TEXT    NOT NULL CHECK (status IN ('active', 'archived')),
    created_at  TEXT    NOT NULL
);

CREATE TABLE threads (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    board_id         INTEGER NOT NULL REFERENCES boards(id),
    author_id        INTEGER NOT NULL REFERENCES users(id),
    title            TEXT    NOT NULL,
    body             TEXT    NOT NULL,
    created_at       TEXT    NOT NULL,
    last_activity_at TEXT    NOT NULL,
    deleted_at       TEXT             -- soft delete: rows are kept as an audit trail
);
CREATE INDEX idx_threads_board_activity ON threads(board_id, last_activity_at DESC);

CREATE TABLE replies (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    thread_id  INTEGER NOT NULL REFERENCES threads(id),
    author_id  INTEGER NOT NULL REFERENCES users(id),
    body       TEXT    NOT NULL,
    created_at TEXT    NOT NULL,
    deleted_at TEXT                   -- soft delete: rows are kept as an audit trail
);
CREATE INDEX idx_replies_thread ON replies(thread_id, id);

-- Room 1 is the shared chat room and has no owner. Every other room belongs to
-- exactly one member and is created in the same transaction as that member
-- (see insertUser in user.go).
CREATE TABLE rooms (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_id    INTEGER UNIQUE REFERENCES users(id),
    description TEXT    NOT NULL DEFAULT '',
    created_at  TEXT    NOT NULL,
    CHECK ((id = 1) = (owner_id IS NULL))
);
INSERT INTO rooms (id, owner_id, description, created_at)
VALUES (1, NULL, 'Everyone is welcome here.', strftime('%Y-%m-%dT%H:%M:%SZ','now'));

CREATE TABLE items (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    room_id     INTEGER NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
    slug        TEXT    NOT NULL,
    name        TEXT    NOT NULL,
    description TEXT    NOT NULL,
    created_by  INTEGER NOT NULL REFERENCES users(id),
    created_at  TEXT    NOT NULL,
    UNIQUE (room_id, slug)
);

CREATE TABLE conversations (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    subject          TEXT    NOT NULL,
    started_by       INTEGER NOT NULL REFERENCES users(id),
    created_at       TEXT    NOT NULL,
    last_activity_at TEXT    NOT NULL
);

CREATE TABLE conversation_members (
    conversation_id INTEGER NOT NULL REFERENCES conversations(id),
    user_id         INTEGER NOT NULL REFERENCES users(id),
    display_id      INTEGER NOT NULL,  -- removed in the conversation-ID commit
    PRIMARY KEY (conversation_id, user_id),
    UNIQUE (user_id, display_id)
);
CREATE INDEX idx_conversation_members_user ON conversation_members(user_id);

CREATE TABLE conversation_messages (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    conversation_id INTEGER NOT NULL REFERENCES conversations(id),
    author_id       INTEGER NOT NULL REFERENCES users(id),
    body            TEXT    NOT NULL,
    created_at      TEXT    NOT NULL
);
CREATE INDEX idx_conversation_messages_conv ON conversation_messages(conversation_id, id);

-- A missing rule means "everyone". object_type is 'room', 'board' or 'thread';
-- permission is 'enter', 'place' or 'post'; base is 'everyone' or 'nobody'.
CREATE TABLE permission_rules (
    object_type TEXT    NOT NULL,
    object_id   INTEGER NOT NULL,
    permission  TEXT    NOT NULL,
    base        TEXT    NOT NULL CHECK (base IN ('everyone', 'nobody')),
    PRIMARY KEY (object_type, object_id, permission)
);

-- Users for whom a rule's base is flipped.
CREATE TABLE permission_exceptions (
    object_type TEXT    NOT NULL,
    object_id   INTEGER NOT NULL,
    permission  TEXT    NOT NULL,
    user_id     INTEGER NOT NULL REFERENCES users(id),
    PRIMARY KEY (object_type, object_id, permission, user_id)
);
