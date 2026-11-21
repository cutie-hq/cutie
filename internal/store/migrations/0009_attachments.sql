-- Attachments (T-13): metadata of files on tickets, a projection of
-- attachment.added / attachment.removed. The bytes live in the blob store
-- as `object`, a name the store chose that belongs to this attachment alone.
CREATE TABLE attachments (
    id           INTEGER PRIMARY KEY,
    n            INTEGER NOT NULL,
    name         TEXT    NOT NULL,
    size         INTEGER NOT NULL,
    content_type TEXT    NOT NULL,
    sha256       TEXT    NOT NULL,
    object       TEXT    NOT NULL,
    author       TEXT    NOT NULL,
    created_at   INTEGER NOT NULL
);
CREATE INDEX attachments_n ON attachments(n, id);
