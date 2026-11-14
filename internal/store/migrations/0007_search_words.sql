-- The workspace's vocabulary (T-44): every unstemmed word in a ticket's
-- title and body or in a comment, for prefix search. tickets_fts holds
-- porter stems, and a prefix only matches a stem, so a half-typed word that
-- runs past its stem ("searchi" for "searching", stem "search") finds
-- nothing. store.Search lists the words that start with a prefix from
-- search_words_v and adds the ones the stem prefix misses to the MATCH.
--
-- One row per text unit, not per ticket: rowid -n is ticket n's title and
-- body, rowid id is comment id. A comment add tokenizes only that comment,
-- not the ticket's thread. detail='none' keeps postings to a row list:
-- only which words exist matters, never where. Contentless with
-- contentless_delete=1, like tickets_fts, so a row is deleted by rowid.
CREATE VIRTUAL TABLE search_words USING fts5(
    text, content='', contentless_delete=1, detail='none', tokenize='unicode61'
);
CREATE VIRTUAL TABLE search_words_v USING fts5vocab(search_words, 'row');

CREATE TRIGGER search_words_ai AFTER INSERT ON tickets BEGIN
    INSERT INTO search_words(rowid, text) VALUES (-new.n, new.title || char(10) || new.body);
END;
CREATE TRIGGER search_words_au AFTER UPDATE ON tickets
WHEN old.title IS NOT new.title OR old.body IS NOT new.body BEGIN
    DELETE FROM search_words WHERE rowid = -old.n;
    INSERT INTO search_words(rowid, text) VALUES (-new.n, new.title || char(10) || new.body);
END;
CREATE TRIGGER search_words_ad AFTER DELETE ON tickets BEGIN
    DELETE FROM search_words WHERE rowid = -old.n;
END;
CREATE TRIGGER search_words_comment_ai AFTER INSERT ON comments BEGIN
    INSERT INTO search_words(rowid, text) VALUES (new.id, new.body);
END;
CREATE TRIGGER search_words_comment_ad AFTER DELETE ON comments BEGIN
    DELETE FROM search_words WHERE rowid = old.id;
END;

-- Backfill: the words the workspace already has.
INSERT INTO search_words(rowid, text) SELECT -n, title || char(10) || body FROM tickets;
INSERT INTO search_words(rowid, text) SELECT id, body FROM comments;
