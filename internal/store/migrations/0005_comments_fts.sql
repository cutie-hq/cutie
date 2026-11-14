-- Full-text search over comments (T-40): a hit on a comment returns its
-- ticket (store.Search maps rowid → comments.n). Comments are only ever
-- inserted or deleted, never edited, so there is no update trigger.
CREATE VIRTUAL TABLE comments_fts USING fts5(
    body, content='comments', content_rowid='id', tokenize='porter unicode61'
);
CREATE TRIGGER comments_fts_ai AFTER INSERT ON comments BEGIN
    INSERT INTO comments_fts(rowid, body) VALUES (new.id, new.body);
END;
CREATE TRIGGER comments_fts_ad AFTER DELETE ON comments BEGIN
    INSERT INTO comments_fts(comments_fts, rowid, body) VALUES ('delete', old.id, old.body);
END;

-- Backfill: index the comments already there.
INSERT INTO comments_fts(comments_fts) VALUES ('rebuild');
