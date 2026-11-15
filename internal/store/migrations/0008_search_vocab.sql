-- How many tickets each indexed term (a porter stem) appears in (T-71).
-- When no ticket matches every word of a search, store.Search falls back to
-- tickets matching any of them, best first, and leaves out the words that
-- appear in too many tickets to tell them apart ("fix", "test"): they would
-- only add cost, scoring thousands of rows, without changing the order.
-- fts5vocab reads tickets_fts's index directly; it stores nothing.
CREATE VIRTUAL TABLE tickets_fts_v USING fts5vocab(tickets_fts, 'row');
