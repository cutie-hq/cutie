-- The agent a comment was posted as (T-203): the name of the token the
-- author authenticated with, '' when the principal is the agent (T-190).
-- The projection of comment.added's optional agent; the desk score counts
-- each identity's passed outcome comments.
ALTER TABLE comments ADD COLUMN agent TEXT NOT NULL DEFAULT '';
