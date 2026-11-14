-- One full-text row per ticket (T-63): title, body and all of its comments,
-- rowid = ticket n. Words AND across the ticket inside one FTS5 MATCH, which
-- stops at the search cap, instead of per-word ticket sets intersected
-- (0005's comments_fts beside tickets_fts).
--
-- Contentless with contentless_delete=1: the index holds postings only, no
-- copy of the text, and a row is deleted by rowid without its old values.
-- Every trigger therefore rebuilds the ticket's row from the tables: delete
-- it, then insert it again from ticket_text. A comment added or deleted
-- re-tokenizes that ticket's whole thread.
DROP TRIGGER comments_fts_ai;
DROP TRIGGER comments_fts_ad;
DROP TABLE comments_fts;
DROP TRIGGER tickets_fts_ai;
DROP TRIGGER tickets_fts_ad;
DROP TRIGGER tickets_fts_au;
DROP TABLE tickets_fts;

-- A ticket's indexed text: the one definition the triggers, the backfill
-- and the store tests share. Comments join in id order.
CREATE VIEW ticket_text(n, title, body, comments) AS
    SELECT t.n, t.title, t.body,
           (SELECT group_concat(c.body, char(10) ORDER BY c.id) FROM comments c WHERE c.n = t.n)
    FROM tickets t;

CREATE VIRTUAL TABLE tickets_fts USING fts5(
    title, body, comments, content='', contentless_delete=1, tokenize='porter unicode61'
);

CREATE TRIGGER tickets_fts_ai AFTER INSERT ON tickets BEGIN
    INSERT INTO tickets_fts(rowid, title, body, comments) SELECT * FROM ticket_text WHERE n = new.n;
END;
-- Status, lease and other field changes leave the row alone.
CREATE TRIGGER tickets_fts_au AFTER UPDATE ON tickets
WHEN old.title IS NOT new.title OR old.body IS NOT new.body BEGIN
    DELETE FROM tickets_fts WHERE rowid = old.n;
    INSERT INTO tickets_fts(rowid, title, body, comments) SELECT * FROM ticket_text WHERE n = new.n;
END;
CREATE TRIGGER tickets_fts_ad AFTER DELETE ON tickets BEGIN
    DELETE FROM tickets_fts WHERE rowid = old.n;
END;
-- A comment on a ticket deleted in the same commit finds no ticket_text
-- row, so its ticket stays out of the index.
CREATE TRIGGER tickets_fts_comment_ai AFTER INSERT ON comments BEGIN
    DELETE FROM tickets_fts WHERE rowid = new.n;
    INSERT INTO tickets_fts(rowid, title, body, comments) SELECT * FROM ticket_text WHERE n = new.n;
END;
CREATE TRIGGER tickets_fts_comment_ad AFTER DELETE ON comments BEGIN
    DELETE FROM tickets_fts WHERE rowid = old.n;
    INSERT INTO tickets_fts(rowid, title, body, comments) SELECT * FROM ticket_text WHERE n = old.n;
END;

-- Backfill: index every ticket the workspace already has.
INSERT INTO tickets_fts(rowid, title, body, comments) SELECT * FROM ticket_text;
