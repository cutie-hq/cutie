-- Agent identities' avatars (T-191): the projection of agent.added. An
-- identity is (principal, agent), agent '' when the principal is the
-- agent (T-190); avatar indexes the UI's sprite set.
CREATE TABLE agents (
    principal TEXT    NOT NULL,
    agent     TEXT    NOT NULL,
    avatar    INTEGER NOT NULL,
    PRIMARY KEY (principal, agent)
);
