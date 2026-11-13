-- Projects (T-50): a workspace has many projects; each owns a ticket id
-- prefix (AUTH in AUTH-12) and numbers its tickets independently. There is
-- no default prefix: a fresh workspace has no projects until an admin
-- creates one.
CREATE TABLE projects (
    id       INTEGER PRIMARY KEY,
    name     TEXT    NOT NULL,
    prefix   TEXT    NOT NULL UNIQUE,
    next_num INTEGER NOT NULL   -- next ticket number; numbers are never reused
);

ALTER TABLE tickets ADD COLUMN project INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tickets ADD COLUMN num     INTEGER NOT NULL DEFAULT 0;

-- The event's external id ("AUTH-3"): the internal number alone no longer
-- names a ticket, and a deleted ticket's id must still read back.
ALTER TABLE events ADD COLUMN id TEXT NOT NULL DEFAULT '';
