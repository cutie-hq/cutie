-- Workspace membership (T-129): the projection of member.added /
-- member.removed. current = 0 is a former member (removed; still named on
-- history, never newly assigned). Email, name and scope live in the
-- control DB, never here.
CREATE TABLE members (
    principal TEXT    PRIMARY KEY,
    current   INTEGER NOT NULL
);
