// Package control is the system database: workspaces, API tokens, invited
// identities, browser sessions, device sign-ins and MCP OAuth clients.
package control

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

const schema = `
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
    revoked_at   INTEGER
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
`

// TokenPrefix marks quick-ticket API tokens (and makes them greppable by
// secret scanners).
const TokenPrefix = "qt_"

type Workspace struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

type TokenInfo struct {
	ID        string `json:"id"` // first 12 hex chars of the hash
	Principal string `json:"principal"`
	Scope     string `json:"scope" enum:"read,write,admin"`
	// Owner is the principal who minted it; absent for tokens made on the
	// server (qt admin), which only admins see.
	Owner     string     `json:"owner,omitempty"`
	Name      string     `json:"name,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
	// ExpiresAt is when a device sign-in's or an MCP client's token stops
	// working unless it is used again (each use pushes it back); absent for
	// other tokens.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

type Control struct {
	db *sql.DB

	mu    sync.Mutex
	cache map[string]cached // hash → actor
}

type cached struct {
	actor model.Actor
	ok    bool
	at    time.Time
}

const authCacheTTL = 30 * time.Second

func Open(path string) (*Control, error) {
	// Requests write this DB concurrently (sessions, sign-ins, tokens), and
	// every transaction here reads then writes. _txlock=immediate takes the
	// write lock at BEGIN, where the busy timeout applies; a deferred
	// transaction whose snapshot went stale fails its write at once with
	// "database is locked".
	db, err := sql.Open("sqlite3", "file:"+url.PathEscape(path)+"?_journal_mode=WAL&_synchronous=FULL&_busy_timeout=5000&_foreign_keys=on&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("control schema: %w", err)
	}
	// parent: the token a token was minted with (MintToken), revoked with it.
	// kind: 'device' for a device sign-in's token (T-115) and 'oauth' for an
	// MCP client's (T-117), which expire after DeviceIdleTTL without use;
	// last_used_at tracks that use.
	if err := addColumns(db, "tokens", "owner TEXT", "name TEXT", "parent TEXT", "kind TEXT", "last_used_at INTEGER"); err != nil {
		db.Close()
		return nil, fmt.Errorf("control schema: %w", err)
	}
	return &Control{db: db, cache: map[string]cached{}}, nil
}

// addColumns adds each column ("name TYPE") the table lacks: the control
// schema only ever grows, and an older system.db gains them on open.
func addColumns(db *sql.DB, table string, cols ...string) error {
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		have[n] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range cols {
		if name, _, _ := strings.Cut(c, " "); !have[name] {
			if _, err := db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + c); err != nil {
				return err
			}
		}
	}
	return nil
}

// clearCache drops every cached authentication, so a revocation takes
// effect at once on this node.
func (c *Control) clearCache() {
	c.mu.Lock()
	c.cache = map[string]cached{}
	c.mu.Unlock()
}

func (c *Control) Close() error { return c.db.Close() }

// SigningKey returns the key that signs attachment URLs, generating it on
// first use. It is read on every call (no cache), so deleting the row
// rotates it at once: a new key is made on next use and every outstanding
// URL stops verifying. INSERT OR IGNORE keeps servers that share the data
// dir (a deploy hand-off) on one key.
func (c *Control) SigningKey() ([]byte, error) {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	if _, err := c.db.Exec(`INSERT OR IGNORE INTO keys(name, secret, created_at) VALUES ('signing', ?, ?)`, k, time.Now().UnixNano()); err != nil {
		return nil, err
	}
	var out []byte
	if err := c.db.QueryRow(`SELECT secret FROM keys WHERE name = 'signing'`).Scan(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func randID(prefix string, n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return prefix + strings.ToLower(strings.TrimRight(base64.RawURLEncoding.EncodeToString(b), "="))
}

func hashToken(raw string) string {
	h := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(h[:])
}

// ValidName checks a workspace or principal name: 1-64 of a-z 0-9 - _ .
func ValidName(s string) error {
	if s == "" || len(s) > 64 {
		return model.Invalid("name must be 1-64 characters")
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return model.Invalid("name %q: use a-z 0-9 - _ .", s)
		}
	}
	return nil
}

// CreateWorkspace registers a workspace. Its tenant database is created
// lazily on first use.
func (c *Control) CreateWorkspace(name string) (*Workspace, error) {
	if err := ValidName(name); err != nil {
		return nil, err
	}
	w := &Workspace{ID: randID("ws_", 9), Name: name, CreatedAt: time.Now().UTC()}
	if _, err := c.db.Exec(`INSERT INTO workspaces(id, name, created_at) VALUES (?, ?, ?)`, w.ID, w.Name, w.CreatedAt.UnixNano()); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, model.Invalid("workspace %q already exists", name)
		}
		return nil, err
	}
	return w, nil
}

// Workspace looks up by id or name.
func (c *Control) Workspace(idOrName string) (*Workspace, error) {
	var w Workspace
	var at int64
	err := c.db.QueryRow(`SELECT id, name, created_at FROM workspaces WHERE id = ? OR name = ?`, idOrName, idOrName).Scan(&w.ID, &w.Name, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.NotFound("workspace %q not found", idOrName)
	}
	if err != nil {
		return nil, err
	}
	w.CreatedAt = time.Unix(0, at).UTC()
	return &w, nil
}

func (c *Control) Workspaces() ([]Workspace, error) {
	rows, err := c.db.Query(`SELECT id, name, created_at FROM workspaces ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Workspace
	for rows.Next() {
		var w Workspace
		var at int64
		if err := rows.Scan(&w.ID, &w.Name, &at); err != nil {
			return nil, err
		}
		w.CreatedAt = time.Unix(0, at).UTC()
		out = append(out, w)
	}
	return out, rows.Err()
}

// CreateToken mints an ownerless token for principal in workspace (the
// server's qt admin). The raw token is returned once and only its hash is
// stored.
func (c *Control) CreateToken(workspaceID, principal string, scope model.Scope) (string, *TokenInfo, error) {
	return c.MintToken(workspaceID, principal, scope, "", "", "")
}

// MaxTokenName bounds a token's label.
const MaxTokenName = 64

// MintToken mints a token owned by owner (a principal; "" for none) with
// an optional label. with is the raw credential the request came with (a
// token or a session id; "" for none). When a token stands behind it,
// directly or as the token a session signed in with, the new token is
// revoked with that one, so a leaked token can't mint its way past its
// own revocation. Who may mint what is the caller's check.
func (c *Control) MintToken(workspaceID, principal string, scope model.Scope, owner, name, with string) (string, *TokenInfo, error) {
	if err := ValidName(principal); err != nil {
		return "", nil, err
	}
	name = strings.TrimSpace(name)
	if len(name) > MaxTokenName {
		return "", nil, model.Invalid("token name must be at most %d bytes", MaxTokenName)
	}
	if scope < model.ScopeRead || scope > model.ScopeAdmin {
		return "", nil, model.Invalid("invalid scope")
	}
	if _, err := c.Workspace(workspaceID); err != nil {
		return "", nil, err
	}
	parent, err := c.tokenBehind(with)
	if err != nil {
		return "", nil, err
	}
	return insertToken(c.db, workspaceID, principal, scope, owner, name, parent, "")
}

// execer is a *sql.DB or a *sql.Tx.
type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// insertToken stores a new token and returns it raw, once. parent is the
// hash of the token it was minted with ("" for none); kind is "",
// "device" or "oauth".
func insertToken(q execer, workspaceID, principal string, scope model.Scope, owner, name, parent, kind string) (string, *TokenInfo, error) {
	raw := randID(TokenPrefix, 32)
	h := hashToken(raw)
	now := time.Now().UTC()
	var lastUsed any
	if idleLapses(kind) {
		lastUsed = now.UnixNano()
	}
	// One statement, so a parent revoked since the request authenticated
	// can't leave a live child behind.
	res, err := q.Exec(`INSERT INTO tokens(hash, workspace_id, principal, scope, created_at, owner, name, parent, kind, last_used_at)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM tokens WHERE hash = ? AND revoked_at IS NOT NULL)`,
		h, workspaceID, principal, scope, now.UnixNano(), nullable(owner), nullable(name), nullable(parent), nullable(kind), lastUsed, parent)
	if err != nil {
		return "", nil, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return "", nil, err
	} else if n == 0 {
		return "", nil, model.Errf(model.CodeUnauthorized, "invalid or revoked token")
	}
	ti := &TokenInfo{ID: h[:12], Principal: principal, Scope: scope.String(), Owner: owner, Name: name, CreatedAt: now}
	if idleLapses(kind) {
		exp := now.Add(DeviceIdleTTL)
		ti.ExpiresAt = &exp
	}
	return raw, ti, nil
}

// tokenBehind is the hash of the token behind a raw credential: the token
// itself, or the one a session signed in with ("" for an OIDC session, or
// no credential).
func (c *Control) tokenBehind(raw string) (string, error) {
	switch {
	case strings.HasPrefix(raw, TokenPrefix):
		return hashToken(raw), nil
	case strings.HasPrefix(raw, SessionPrefix):
		var h sql.NullString
		err := c.db.QueryRow(`SELECT token_hash FROM sessions WHERE hash = ?`, hashToken(raw)).Scan(&h)
		if errors.Is(err, sql.ErrNoRows) {
			return "", model.Errf(model.CodeUnauthorized, "session expired or signed out").WithHint("sign in again")
		}
		return h.String, err
	}
	return "", nil
}

// revokeMinted revokes every live token minted with a revoked one,
// however long the chain (MintToken's parent).
func revokeMinted(tx *sql.Tx, now int64) error {
	_, err := tx.Exec(`
		WITH RECURSIVE gone(hash) AS (
			SELECT hash FROM tokens WHERE revoked_at IS NOT NULL
			UNION SELECT t.hash FROM tokens t JOIN gone ON t.parent = gone.hash
		)
		UPDATE tokens SET revoked_at = ? WHERE revoked_at IS NULL AND hash IN (SELECT hash FROM gone)`, now)
	return err
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Tokens lists every token in the workspace (admin).
func (c *Control) Tokens(workspaceID string) ([]TokenInfo, error) {
	return c.tokens(`WHERE workspace_id = ?`, workspaceID)
}

// TokensOwnedBy lists the tokens owner minted.
func (c *Control) TokensOwnedBy(workspaceID, owner string) ([]TokenInfo, error) {
	return c.tokens(`WHERE workspace_id = ? AND owner = ?`, workspaceID, owner)
}

func (c *Control) tokens(where string, args ...any) ([]TokenInfo, error) {
	rows, err := c.db.Query(`SELECT hash, principal, scope, created_at, revoked_at, coalesce(owner, ''), coalesce(name, ''), coalesce(kind, ''), coalesce(last_used_at, 0) FROM tokens `+where+` ORDER BY created_at`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TokenInfo
	for rows.Next() {
		var h, p, owner, name, kind string
		var sc model.Scope
		var at, used int64
		var rev sql.NullInt64
		if err := rows.Scan(&h, &p, &sc, &at, &rev, &owner, &name, &kind, &used); err != nil {
			return nil, err
		}
		ti := TokenInfo{ID: h[:12], Principal: p, Scope: sc.String(), Owner: owner, Name: name, CreatedAt: time.Unix(0, at).UTC()}
		if rev.Valid {
			t := time.Unix(0, rev.Int64).UTC()
			ti.RevokedAt = &t
		}
		if idleLapses(kind) {
			t := time.Unix(0, used).Add(DeviceIdleTTL).UTC()
			ti.ExpiresAt = &t
		}
		out = append(out, ti)
	}
	return out, rows.Err()
}

// RevokeToken revokes by token id (a unique hex prefix of the hash), any
// owner's (admin), and every token minted with it. The local auth cache is
// cleared, so revocation is immediate on this node.
func (c *Control) RevokeToken(workspaceID, id string) error {
	return c.revokeToken(workspaceID, id, "", model.ScopeAdmin)
}

// RevokeOwnedToken revokes one of owner's tokens of at most scope (the
// caller's own, as for minting); anyone else's, an ownerless one or a
// stronger one is not found.
func (c *Control) RevokeOwnedToken(workspaceID, id, owner string, scope model.Scope) error {
	if owner == "" {
		return model.NotFound("no active token %q", id)
	}
	return c.revokeToken(workspaceID, id, owner, scope)
}

func (c *Control) revokeToken(workspaceID, id, owner string, upTo model.Scope) error {
	id = strings.ToLower(id)
	if len(id) < 8 || len(id) > 64 || strings.Trim(id, "0123456789abcdef") != "" {
		return model.Invalid("token id must be 8-64 hex characters")
	}
	tx, err := c.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var matches int
	// owner "" matches every token; otherwise only that owner's, up to upTo.
	const mine = ` AND (? = '' OR (owner = ? AND scope <= ?))`
	if err := tx.QueryRow(`SELECT count(*) FROM tokens WHERE workspace_id = ? AND substr(hash, 1, ?) = ? AND revoked_at IS NULL`+mine,
		workspaceID, len(id), id, owner, owner, upTo).Scan(&matches); err != nil {
		return err
	}
	switch {
	case matches == 0:
		return model.NotFound("no active token %q", id)
	case matches > 1:
		return model.Invalid("token id %q matches %d tokens; use a longer prefix", id, matches)
	}
	now := time.Now().UnixNano()
	if _, err := tx.Exec(`UPDATE tokens SET revoked_at = ? WHERE workspace_id = ? AND substr(hash, 1, ?) = ? AND revoked_at IS NULL`+mine,
		now, workspaceID, len(id), id, owner, owner, upTo); err != nil {
		return err
	}
	if err := revokeMinted(tx, now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	c.clearCache()
	return nil
}

// Authenticate resolves a bearer token to an actor.
func (c *Control) Authenticate(raw string) (model.Actor, error) {
	unauth := model.Errf(model.CodeUnauthorized, "invalid or revoked token")
	if !strings.HasPrefix(raw, TokenPrefix) {
		return model.Actor{}, unauth
	}
	return c.cachedAuth(hashToken(raw), unauth, func(h string) (model.Actor, error) {
		var a model.Actor
		var kind string
		var used int64
		err := c.db.QueryRow(`SELECT workspace_id, principal, scope, coalesce(kind, ''), coalesce(last_used_at, 0) FROM tokens WHERE hash = ? AND revoked_at IS NULL`, h).
			Scan(&a.Workspace, &a.Name, &a.Scope, &kind, &used)
		if err != nil || !idleLapses(kind) {
			return a, err
		}
		// A device or OAuth token lapses after DeviceIdleTTL unused; each use (at
		// most one write per lastSeenEvery) pushes that back.
		now := time.Now()
		idle := now.Sub(time.Unix(0, used))
		if idle > DeviceIdleTTL {
			return model.Actor{}, sql.ErrNoRows
		}
		if idle > lastSeenEvery {
			if _, err := c.db.Exec(`UPDATE tokens SET last_used_at = ? WHERE hash = ?`, now.UnixNano(), h); err != nil {
				return a, err
			}
		}
		return a, nil
	})
}

// cachedAuth answers from the auth cache, or runs lookup (which returns
// sql.ErrNoRows for "no such credential") and caches the answer, either
// way, for authCacheTTL. Token and session hashes share the cache: they
// are hashes of differently prefixed secrets, so they cannot collide.
func (c *Control) cachedAuth(h string, unauth error, lookup func(h string) (model.Actor, error)) (model.Actor, error) {
	now := time.Now()
	c.mu.Lock()
	if e, ok := c.cache[h]; ok && now.Sub(e.at) < authCacheTTL {
		c.mu.Unlock()
		if !e.ok {
			return model.Actor{}, unauth
		}
		return e.actor, nil
	}
	c.mu.Unlock()

	a, err := lookup(h)
	ok := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return model.Actor{}, err
	}
	c.mu.Lock()
	if len(c.cache) > 100_000 {
		c.cache = map[string]cached{}
	}
	c.cache[h] = cached{actor: a, ok: ok, at: now}
	c.mu.Unlock()
	if !ok {
		return model.Actor{}, unauth
	}
	return a, nil
}
