-- The control DB (system.db) as of T-124. Every statement is IF NOT EXISTS
-- because a system.db from before migrations is baselined by running this
-- file over it (see baseline in migrate.go); later changes go in
-- 0002_*.sql onward.
CREATE TABLE IF NOT EXISTS workspaces (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS tokens (
    hash         TEXT PRIMARY KEY,           -- sha256(raw token), hex
    workspace_id TEXT NOT NULL REFERENCES workspaces(id),
    principal    TEXT NOT NULL,
    scope        INTEGER NOT NULL,
    created_at   INTEGER NOT NULL,
    revoked_at   INTEGER,
    owner        TEXT,                       -- the principal who minted it
    name         TEXT,
    -- the token it was minted with (MintToken), revoked with it
    parent       TEXT,
    -- 'device' for a device sign-in's token (T-115), 'oauth' for an MCP
    -- client's (T-117): both expire after DeviceIdleTTL without use, which
    -- last_used_at tracks.
    kind         TEXT,
    last_used_at INTEGER
);
CREATE INDEX IF NOT EXISTS tokens_ws ON tokens(workspace_id);
-- People invited to sign in through OIDC (T-114). An admin invites an
-- email; the first sign-in with that verified email binds (issuer,
-- subject), and later sign-ins match on those alone. One workspace per
-- email for now (a picker would make email unique per workspace).
CREATE TABLE IF NOT EXISTS identities (
    id           TEXT PRIMARY KEY,
    workspace_id TEXT NOT NULL REFERENCES workspaces(id),
    email        TEXT NOT NULL UNIQUE,       -- lowercased
    principal    TEXT NOT NULL,
    scope        INTEGER NOT NULL,
    issuer       TEXT,                       -- set on first sign-in
    subject      TEXT,
    created_at   INTEGER NOT NULL,
    bound_at     INTEGER
);
CREATE UNIQUE INDEX IF NOT EXISTS identities_sub ON identities(issuer, subject) WHERE subject IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS identities_principal ON identities(workspace_id, principal);
-- Browser sessions: the qt_session cookie holds the raw id, only its hash
-- is stored. A session comes from a token sign-in (token_hash) or an OIDC
-- sign-in (identity_id), and ends with its source.
CREATE TABLE IF NOT EXISTS sessions (
    hash         TEXT PRIMARY KEY,           -- sha256(raw id), hex
    workspace_id TEXT NOT NULL REFERENCES workspaces(id),
    principal    TEXT NOT NULL,
    scope        INTEGER NOT NULL,
    method       TEXT NOT NULL,              -- token | oidc
    token_hash   TEXT,
    identity_id  TEXT,
    created_at   INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS sessions_ws ON sessions(workspace_id);
-- Device sign-ins in progress (T-115, RFC 8628): the CLI holds the device
-- code, the person types the user code into /device. Both are stored
-- hashed. Approval records the session that approved and the scope; the
-- CLI's next poll mints the token and deletes the row.
CREATE TABLE IF NOT EXISTS device_grants (
    hash         TEXT PRIMARY KEY,           -- sha256(device code), hex
    user_hash    TEXT NOT NULL UNIQUE,       -- sha256(normalized user code)
    device       TEXT NOT NULL,
    client       TEXT NOT NULL,
    ip           TEXT NOT NULL,
    created_at   INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL,
    interval_ns  INTEGER NOT NULL,
    polled_at    INTEGER,
    state        TEXT NOT NULL,              -- pending | approved | denied
    session_hash TEXT,                       -- the approving session
    scope        INTEGER
);
-- MCP OAuth clients (T-117, RFC 7591): registered by the clients
-- themselves, public (no secret). used_at is the last approval.
CREATE TABLE IF NOT EXISTS oauth_clients (
    id            TEXT PRIMARY KEY,          -- qc_<random>, public
    name          TEXT NOT NULL,
    redirect_uris TEXT NOT NULL,             -- JSON array
    created_at    INTEGER NOT NULL,
    used_at       INTEGER
);
-- Authorization codes, stored hashed: the approval (client, redirect URI,
-- PKCE challenge, scope, token name, approving session) until the client
-- exchanges it. token_hash marks it used, so a replay revokes that token.
CREATE TABLE IF NOT EXISTS oauth_codes (
    hash         TEXT PRIMARY KEY,           -- sha256(code), hex
    client_id    TEXT NOT NULL,
    redirect_uri TEXT NOT NULL,
    challenge    TEXT NOT NULL,              -- PKCE S256
    scope        INTEGER NOT NULL,
    name         TEXT NOT NULL,
    session_hash TEXT NOT NULL,
    expires_at   INTEGER NOT NULL,
    token_hash   TEXT
);
-- Server secrets, created on first use. signing signs short-lived
-- attachment URLs (T-13); deleting its row rotates it.
CREATE TABLE IF NOT EXISTS keys (
    name       TEXT PRIMARY KEY,
    secret     BLOB NOT NULL,
    created_at INTEGER NOT NULL
);
