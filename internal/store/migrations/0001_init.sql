-- Tenant database. Memory is a projection of these tables; events is the
-- append-only source of truth (and the watch cursor).

CREATE TABLE events (
    seq     INTEGER PRIMARY KEY,
    ts      INTEGER NOT NULL,          -- unix nanos
    actor   TEXT    NOT NULL,
    type    TEXT    NOT NULL,
    ticket  INTEGER NOT NULL DEFAULT 0,
    payload TEXT
);
CREATE INDEX events_ticket ON events(ticket, seq);

CREATE TABLE tickets (
    n           INTEGER PRIMARY KEY,
    title       TEXT    NOT NULL,
    body        TEXT    NOT NULL DEFAULT '',
    status_id   INTEGER NOT NULL,
    assignee    TEXT    NOT NULL DEFAULT '',
    priority    INTEGER NOT NULL,
    labels      TEXT    NOT NULL DEFAULT '[]',  -- JSON array of label ids
    parent      INTEGER NOT NULL DEFAULT 0,
    depends_on  TEXT    NOT NULL DEFAULT '[]',  -- JSON array of ticket numbers
    links       TEXT    NOT NULL DEFAULT '[]',  -- JSON array of {type,target}
    meta        TEXT,
    version     INTEGER NOT NULL,
    created_seq INTEGER NOT NULL,
    updated_seq INTEGER NOT NULL,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);

CREATE VIRTUAL TABLE tickets_fts USING fts5(
    title, body, content='tickets', content_rowid='n', tokenize='porter unicode61'
);
CREATE TRIGGER tickets_fts_ai AFTER INSERT ON tickets BEGIN
    INSERT INTO tickets_fts(rowid, title, body) VALUES (new.n, new.title, new.body);
END;
CREATE TRIGGER tickets_fts_ad AFTER DELETE ON tickets BEGIN
    INSERT INTO tickets_fts(tickets_fts, rowid, title, body) VALUES ('delete', old.n, old.title, old.body);
END;
CREATE TRIGGER tickets_fts_au AFTER UPDATE ON tickets
WHEN old.title IS NOT new.title OR old.body IS NOT new.body BEGIN
    INSERT INTO tickets_fts(tickets_fts, rowid, title, body) VALUES ('delete', old.n, old.title, old.body);
    INSERT INTO tickets_fts(rowid, title, body) VALUES (new.n, new.title, new.body);
END;

CREATE TABLE labels (
    id   INTEGER PRIMARY KEY,
    name TEXT NOT NULL UNIQUE
);

CREATE TABLE statuses (
    id             INTEGER PRIMARY KEY,
    name           TEXT    NOT NULL UNIQUE,
    category       INTEGER NOT NULL,
    position       INTEGER NOT NULL,
    satisfies_deps INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE comments (
    id         INTEGER PRIMARY KEY,
    n          INTEGER NOT NULL,
    author     TEXT    NOT NULL,
    body       TEXT    NOT NULL,
    seq        INTEGER NOT NULL,
    created_at INTEGER NOT NULL
);
CREATE INDEX comments_n ON comments(n, id);

CREATE TABLE leases (
    n           INTEGER PRIMARY KEY,
    holder      TEXT    NOT NULL,
    status_id   INTEGER NOT NULL,
    acquired_at INTEGER NOT NULL,
    expires_at  INTEGER NOT NULL
);

CREATE TABLE idempotency (
    key  TEXT PRIMARY KEY,
    body BLOB    NOT NULL,
    at   INTEGER NOT NULL
);

-- settings (JSON), last_seq, next_comment_id
CREATE TABLE kv (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
