// Package control is the system database: workspaces and API tokens.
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
	ID        string     `json:"id"` // first 12 hex chars of the hash
	Principal string     `json:"principal"`
	Scope     string     `json:"scope" enum:"read,write,admin"`
	CreatedAt time.Time  `json:"created_at"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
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
	db, err := sql.Open("sqlite3", "file:"+url.PathEscape(path)+"?_journal_mode=WAL&_synchronous=FULL&_busy_timeout=5000&_foreign_keys=on")
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("control schema: %w", err)
	}
	return &Control{db: db, cache: map[string]cached{}}, nil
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

// CreateToken mints a token for principal in workspace. The raw token is
// returned once and only its hash is stored.
func (c *Control) CreateToken(workspaceID, principal string, scope model.Scope) (string, *TokenInfo, error) {
	if err := ValidName(principal); err != nil {
		return "", nil, err
	}
	if scope < model.ScopeRead || scope > model.ScopeAdmin {
		return "", nil, model.Invalid("invalid scope")
	}
	if _, err := c.Workspace(workspaceID); err != nil {
		return "", nil, err
	}
	raw := randID(TokenPrefix, 32)
	h := hashToken(raw)
	now := time.Now().UTC()
	if _, err := c.db.Exec(`INSERT INTO tokens(hash, workspace_id, principal, scope, created_at) VALUES (?, ?, ?, ?, ?)`,
		h, workspaceID, principal, scope, now.UnixNano()); err != nil {
		return "", nil, err
	}
	return raw, &TokenInfo{ID: h[:12], Principal: principal, Scope: scope.String(), CreatedAt: now}, nil
}

func (c *Control) Tokens(workspaceID string) ([]TokenInfo, error) {
	rows, err := c.db.Query(`SELECT hash, principal, scope, created_at, revoked_at FROM tokens WHERE workspace_id = ? ORDER BY created_at`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TokenInfo
	for rows.Next() {
		var h, p string
		var sc model.Scope
		var at int64
		var rev sql.NullInt64
		if err := rows.Scan(&h, &p, &sc, &at, &rev); err != nil {
			return nil, err
		}
		ti := TokenInfo{ID: h[:12], Principal: p, Scope: sc.String(), CreatedAt: time.Unix(0, at).UTC()}
		if rev.Valid {
			t := time.Unix(0, rev.Int64).UTC()
			ti.RevokedAt = &t
		}
		out = append(out, ti)
	}
	return out, rows.Err()
}

// RevokeToken revokes by token id (a unique hex prefix of the hash). The
// local auth cache is cleared, so revocation is immediate on this node.
func (c *Control) RevokeToken(workspaceID, id string) error {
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
	if err := tx.QueryRow(`SELECT count(*) FROM tokens WHERE workspace_id = ? AND substr(hash, 1, ?) = ? AND revoked_at IS NULL`,
		workspaceID, len(id), id).Scan(&matches); err != nil {
		return err
	}
	switch {
	case matches == 0:
		return model.NotFound("no active token %q", id)
	case matches > 1:
		return model.Invalid("token id %q matches %d tokens; use a longer prefix", id, matches)
	}
	if _, err := tx.Exec(`UPDATE tokens SET revoked_at = ? WHERE workspace_id = ? AND substr(hash, 1, ?) = ? AND revoked_at IS NULL`,
		time.Now().UnixNano(), workspaceID, len(id), id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	c.mu.Lock()
	c.cache = map[string]cached{}
	c.mu.Unlock()
	return nil
}

// Authenticate resolves a bearer token to an actor.
func (c *Control) Authenticate(raw string) (model.Actor, error) {
	unauth := model.Errf(model.CodeUnauthorized, "invalid or revoked token")
	if !strings.HasPrefix(raw, TokenPrefix) {
		return model.Actor{}, unauth
	}
	h := hashToken(raw)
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

	var a model.Actor
	err := c.db.QueryRow(`SELECT workspace_id, principal, scope FROM tokens WHERE hash = ? AND revoked_at IS NULL`, h).
		Scan(&a.Workspace, &a.Name, &a.Scope)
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
