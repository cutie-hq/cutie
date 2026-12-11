-- The audit log (T-185): one row per control-plane change (tokens, invites,
-- sign-ins, device and MCP approvals, CI policies), written in the same
-- transaction as the change. Ticket and workspace-admin changes are in each
-- workspace's event log, not here. Rows hold ids and names, never a secret
-- or an invitee's email. Kept forever; the triggers make the table append-only.
CREATE TABLE audit (
    seq          INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id TEXT NOT NULL,
    at           INTEGER NOT NULL,
    actor        TEXT,                       -- the principal; NULL for qt admin
    via          TEXT NOT NULL,              -- token:<id> | session:<id> | qt admin | ci:<policy> | oidc | oauth:<client>
    action       TEXT NOT NULL,
    target       TEXT,
    detail       TEXT                        -- JSON object of strings
);
CREATE INDEX audit_ws ON audit(workspace_id, seq);
CREATE TRIGGER audit_no_update BEFORE UPDATE ON audit BEGIN SELECT RAISE(ABORT, 'audit is append-only'); END;
CREATE TRIGGER audit_no_delete BEFORE DELETE ON audit BEGIN SELECT RAISE(ABORT, 'audit is append-only'); END;
-- INSERT OR REPLACE deletes the old row without firing audit_no_delete.
CREATE TRIGGER audit_no_replace BEFORE INSERT ON audit WHEN NEW.seq IN (SELECT seq FROM audit) BEGIN SELECT RAISE(ABORT, 'audit is append-only'); END;
