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

-- A workspace that already issued ids keeps them: its T-n ids are out in
-- comments, commits and merge requests. Those tickets become project 1,
-- prefix T, numbered as before. One that never issued an id gets no project.
-- The name must match engine.LegacyProjectName (replay recreates it).
INSERT INTO projects(id, name, prefix, next_num)
    SELECT 1, 'Main', 'T', MAX(ticket) + 1 FROM events WHERE ticket > 0 HAVING COUNT(*) > 0;

ALTER TABLE tickets ADD COLUMN project INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tickets ADD COLUMN num     INTEGER NOT NULL DEFAULT 0;
UPDATE tickets SET project = 1, num = n;

-- The event's external id ("AUTH-3"): the internal number alone no longer
-- names a ticket, and a deleted ticket's id must still read back.
ALTER TABLE events ADD COLUMN id TEXT NOT NULL DEFAULT '';
UPDATE events SET id = 'T-' || ticket WHERE ticket <> 0;
