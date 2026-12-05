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
	"net/url"
	"strings"
	"sync"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/cutie-hq/cutie/internal/model"
)

// TokenPrefix marks cutie API tokens (and makes them greppable by
// secret scanners).
const TokenPrefix = "cutie_"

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
	exp   time.Time // the credential's own expiry; zero for none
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
	if err := migrate(db, path); err != nil {
		db.Close()
		return nil, err
	}
	return &Control{db: db, cache: map[string]cached{}}, nil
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

// ValidPrincipal checks a principal name: ValidName, and not a reserved
// one. "me" and "-" name the caller and nobody wherever a person is named
// (assignee, reporter), so no one could be assigned a principal spelled
// that way; "system" is the server's own actor (engine.SystemActor), so
// history could not tell the server from someone named after it.
func ValidPrincipal(s string) error {
	switch s {
	case "me", "-":
		return model.Invalid("principal %q is reserved: it means the caller or nobody where a person is named", s).WithHint("pick another name")
	case "system":
		return model.Invalid("principal %q is reserved: it is the server's own actor", s).WithHint("pick another name")
	}
	return ValidName(s)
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

// CheckTokenName reports whether name fits a token's label. The mint
// handler runs it before a service principal's member event.
func CheckTokenName(name string) error {
	if len(strings.TrimSpace(name)) > MaxTokenName {
		return model.Invalid("token name must be at most %d bytes", MaxTokenName)
	}
	return nil
}

// MintToken mints a token owned by owner (a principal; "" for none) with
// an optional label. with is the raw credential the request came with (a
// token or a session id; "" for none). When a token stands behind it,
// directly or as the token a session signed in with, the new token is
// revoked with that one, so a leaked token can't mint its way past its
// own revocation. Who may mint what is the caller's check.
func (c *Control) MintToken(workspaceID, principal string, scope model.Scope, owner, name, with string) (string, *TokenInfo, error) {
	if err := ValidPrincipal(principal); err != nil {
		return "", nil, err
	}
	if err := CheckTokenName(name); err != nil {
		return "", nil, err
	}
	name = strings.TrimSpace(name)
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
	if parent != "" {
		if ci, err := c.isCIToken(parent); err != nil {
			return "", nil, err
		} else if ci {
			return "", nil, errCIToken
		}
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
	// CI tokens are left out: one per job, unowned, and they lapse on their
	// own within minutes (deleting their policy revokes them).
	rows, err := c.db.Query(`SELECT hash, principal, scope, created_at, revoked_at, coalesce(owner, ''), coalesce(name, ''), coalesce(kind, ''), coalesce(last_used_at, 0) FROM tokens `+where+` AND coalesce(kind, '') <> 'ci' ORDER BY created_at`, args...)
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

// ActiveToken finds the unrevoked token with id (a unique hex prefix of
// the hash, as for revoking): its principal and owner.
func (c *Control) ActiveToken(workspaceID, id string) (*TokenInfo, error) {
	tx, err := c.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	h, err := findToken(tx, workspaceID, id, "", model.ScopeAdmin)
	if err != nil {
		return nil, err
	}
	var t TokenInfo
	err = tx.QueryRow(`SELECT principal, coalesce(owner, '') FROM tokens WHERE hash = ?`, h).Scan(&t.Principal, &t.Owner)
	return &t, err
}

func (c *Control) revokeToken(workspaceID, id, owner string, upTo model.Scope) error {
	tx, err := c.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	h, err := findToken(tx, workspaceID, id, owner, upTo)
	if err != nil {
		return err
	}
	now := time.Now().UnixNano()
	if _, err := tx.Exec(`UPDATE tokens SET revoked_at = ? WHERE hash = ?`, now, h); err != nil {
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

// findToken resolves a token id (a unique hex prefix of the hash) to the
// hash of a live token in workspace. owner "" matches every token;
// otherwise only that owner's, up to upTo (anyone else's is not found).
func findToken(tx *sql.Tx, workspaceID, id, owner string, upTo model.Scope) (string, error) {
	id = strings.ToLower(id)
	if len(id) < 8 || len(id) > 64 || strings.Trim(id, "0123456789abcdef") != "" {
		return "", model.Invalid("token id must be 8-64 hex characters")
	}
	const where = `FROM tokens WHERE workspace_id = ? AND substr(hash, 1, ?) = ? AND revoked_at IS NULL AND (? = '' OR (owner = ? AND scope <= ?))`
	args := []any{workspaceID, len(id), id, owner, owner, upTo}
	var matches int
	if err := tx.QueryRow(`SELECT count(*) `+where, args...).Scan(&matches); err != nil {
		return "", err
	}
	switch {
	case matches == 0:
		return "", model.NotFound("no active token %q", id)
	case matches > 1:
		return "", model.Invalid("token id %q matches %d tokens; use a longer prefix", id, matches)
	}
	var h string
	err := tx.QueryRow(`SELECT hash `+where, args...).Scan(&h)
	return h, err
}

// RotateToken replaces a token's secret (any owner's: admin, qt admin).
// with is the raw credential the request came with, as for MintToken. See
// rotateToken.
func (c *Control) RotateToken(workspaceID, id, with string) (string, *TokenInfo, error) {
	return c.rotateToken(workspaceID, id, "", model.ScopeAdmin, with)
}

// RotateOwnedToken rotates one of owner's tokens of at most scope, on the
// same terms as RevokeOwnedToken.
func (c *Control) RotateOwnedToken(workspaceID, id, owner string, scope model.Scope, with string) (string, *TokenInfo, error) {
	if owner == "" {
		return "", nil, model.NotFound("no active token %q", id)
	}
	return c.rotateToken(workspaceID, id, owner, scope, with)
}

// rotateToken mints a token with the old one's principal, owner, scope and
// name, moves the tokens minted with the old one to it, and revokes the old
// one, in one transaction. Nothing cascades, and nothing in the workspace
// changes: membership, assignments and leases stay. Sessions signed in with
// the old token end, as on revoke. Only static tokens rotate: device,
// MCP-client and CI tokens are replaced by their own flows. A rotation is a
// mint, so it keeps MintToken's lineage: a CI token can't rotate, and the
// new token is revoked with the token behind with. The raw token is
// returned once; its id is new (ids are hash prefixes).
func (c *Control) rotateToken(workspaceID, id, owner string, upTo model.Scope, with string) (string, *TokenInfo, error) {
	behind, err := c.tokenBehind(with)
	if err != nil {
		return "", nil, err
	}
	if behind != "" {
		if ci, err := c.isCIToken(behind); err != nil {
			return "", nil, err
		} else if ci {
			return "", nil, errCIToken
		}
	}
	tx, err := c.db.Begin()
	if err != nil {
		return "", nil, err
	}
	defer tx.Rollback()
	old, err := findToken(tx, workspaceID, id, owner, upTo)
	if err != nil {
		return "", nil, err
	}
	var principal, tokOwner, name, parent, kind string
	var sc model.Scope
	if err := tx.QueryRow(`SELECT principal, scope, coalesce(owner, ''), coalesce(name, ''), coalesce(parent, ''), coalesce(kind, '') FROM tokens WHERE hash = ?`, old).
		Scan(&principal, &sc, &tokOwner, &name, &parent, &kind); err != nil {
		return "", nil, err
	}
	switch kind {
	case "":
	case TokenDevice:
		return "", nil, model.Invalid("a device sign-in's token doesn't rotate").WithHint("run qt auth login again on that device: it replaces the token")
	case TokenOAuth:
		return "", nil, model.Invalid("an MCP client's token doesn't rotate").WithHint("revoke it and connect the client again")
	case TokenCI:
		return "", nil, model.Invalid("a CI job's token doesn't rotate").WithHint("it lapses within minutes; the next job exchanges a new one")
	default:
		return "", nil, model.Invalid("a %s token doesn't rotate", kind)
	}
	// Revoked with the token the request came with, as any mint is, so a
	// leaked token can't rotate its way past its own revocation. A token
	// rotating itself, or a request with none behind it (an OIDC sign-in,
	// qt admin), keeps the old one's parent. (A token minted with the old one
	// that rotates it ends up its new parent's child too: each then revokes
	// the other, and revokeMinted's UNION ends the walk.)
	if behind != "" && behind != old {
		parent = behind
	}
	raw, info, err := insertToken(tx, workspaceID, principal, sc, tokOwner, name, parent, "")
	if err != nil {
		return "", nil, err
	}
	if _, err := tx.Exec(`UPDATE tokens SET parent = ? WHERE parent = ?`, hashToken(raw), old); err != nil {
		return "", nil, err
	}
	if _, err := tx.Exec(`UPDATE tokens SET revoked_at = ? WHERE hash = ?`, time.Now().UnixNano(), old); err != nil {
		return "", nil, err
	}
	if err := tx.Commit(); err != nil {
		return "", nil, err
	}
	c.clearCache()
	return raw, info, nil
}

// Authenticate resolves a bearer token to an actor.
func (c *Control) Authenticate(raw string) (model.Actor, error) {
	unauth := model.Errf(model.CodeUnauthorized, "invalid or revoked token")
	if !strings.HasPrefix(raw, TokenPrefix) {
		return model.Actor{}, unauth
	}
	return c.cachedAuth(hashToken(raw), unauth, func(h string) (model.Actor, time.Time, error) {
		var a model.Actor
		var kind string
		var used, expires int64
		err := c.db.QueryRow(`SELECT workspace_id, principal, scope, coalesce(kind, ''), coalesce(last_used_at, 0), coalesce(expires_at, 0) FROM tokens WHERE hash = ? AND revoked_at IS NULL`, h).
			Scan(&a.Workspace, &a.Name, &a.Scope, &kind, &used, &expires)
		if err != nil {
			return a, time.Time{}, err
		}
		if expires != 0 {
			// A CI token: dead at expires_at, and cached no longer than that.
			exp := time.Unix(0, expires)
			if !time.Now().Before(exp) {
				return model.Actor{}, time.Time{}, sql.ErrNoRows
			}
			return a, exp, nil
		}
		if !idleLapses(kind) {
			return a, time.Time{}, nil
		}
		// A device or OAuth token lapses after DeviceIdleTTL unused; each use (at
		// most one write per lastSeenEvery) pushes that back.
		now := time.Now()
		idle := now.Sub(time.Unix(0, used))
		if idle > DeviceIdleTTL {
			return model.Actor{}, time.Time{}, sql.ErrNoRows
		}
		if idle > lastSeenEvery {
			if _, err := c.db.Exec(`UPDATE tokens SET last_used_at = ? WHERE hash = ?`, now.UnixNano(), h); err != nil {
				return a, time.Time{}, err
			}
		}
		return a, time.Time{}, nil
	})
}

// cachedAuth answers from the auth cache, or runs lookup (which returns
// sql.ErrNoRows for "no such credential", and the credential's expiry or
// zero) and caches the answer, either way, for authCacheTTL, never past
// that expiry. Token and session hashes share the cache: they
// are hashes of differently prefixed secrets, so they cannot collide.
func (c *Control) cachedAuth(h string, unauth error, lookup func(h string) (model.Actor, time.Time, error)) (model.Actor, error) {
	now := time.Now()
	c.mu.Lock()
	if e, ok := c.cache[h]; ok && now.Sub(e.at) < authCacheTTL && (e.exp.IsZero() || now.Before(e.exp)) {
		c.mu.Unlock()
		if !e.ok {
			return model.Actor{}, unauth
		}
		return e.actor, nil
	}
	c.mu.Unlock()

	a, exp, err := lookup(h)
	ok := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return model.Actor{}, err
	}
	c.mu.Lock()
	if len(c.cache) > 100_000 {
		c.cache = map[string]cached{}
	}
	c.cache[h] = cached{actor: a, ok: ok, at: now, exp: exp}
	c.mu.Unlock()
	if !ok {
		return model.Actor{}, unauth
	}
	return a, nil
}
