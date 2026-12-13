-- Outcome comments (T-224): a comment can carry its stage's result,
-- 'passed' or 'failed'; '' is an ordinary comment. The projection of
-- comment.added's optional outcome.
ALTER TABLE comments ADD COLUMN outcome TEXT NOT NULL DEFAULT '';
