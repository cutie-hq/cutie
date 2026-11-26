-- CI trust policies (T-133): a CI job's OIDC token (GitLab id_tokens,
-- GitHub Actions) whose issuer, audience and claims match a policy is
-- exchanged for a short-lived token acting as the policy's principal.
-- claims is a JSON object of claim name -> glob ('{}' for none).
CREATE TABLE ci_policies (
    id           TEXT PRIMARY KEY,           -- cp_<random>
    workspace_id TEXT NOT NULL REFERENCES workspaces(id),
    issuer       TEXT NOT NULL,
    audience     TEXT NOT NULL,
    subject      TEXT NOT NULL,              -- glob over the sub claim
    claims       TEXT NOT NULL,
    scope        INTEGER NOT NULL,           -- read or write, never admin
    principal    TEXT NOT NULL,
    created_by   TEXT,
    created_at   INTEGER NOT NULL
);
CREATE INDEX ci_policies_issuer ON ci_policies(issuer);
-- A CI token (kind 'ci') stops working at expires_at, and is revoked with
-- the policy it was exchanged under.
ALTER TABLE tokens ADD COLUMN expires_at INTEGER;
ALTER TABLE tokens ADD COLUMN policy TEXT;
