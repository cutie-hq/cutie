package control

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

// SessionPrefix marks a browser session id, the value of the cutie_session
// cookie. It is never a token: a token sign-in gets a session too.
const SessionPrefix = "cs_"

// SessionTTL is a session's absolute lifetime.
const SessionTTL = 30 * 24 * time.Hour

// lastSeenEvery bounds how often authentication records a session's use.
const lastSeenEvery = 5 * time.Minute

// Session methods: how the browser signed in.
const (
	SessionToken = "token"
	SessionOIDC  = "oidc"
)

type SessionInfo struct {
	ID         string    `json:"id"` // first 12 hex chars of the hash
	Principal  string    `json:"principal"`
	Scope      string    `json:"scope" enum:"read,write,admin"`
	Method     string    `json:"method" enum:"token,oidc"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	// Current marks the session the request came from.
	Current bool `json:"current,omitempty"`
}

// SessionID is the listed id of a raw session id.
func SessionID(raw string) string { return hashToken(raw)[:12] }

// SessionFromToken signs a browser in with a token: the session lasts
// until it expires, is revoked, or the token is.
func (c *Control) SessionFromToken(rawToken string) (string, model.Actor, error) {
	a, err := c.Authenticate(rawToken)
	if err != nil {
		return "", model.Actor{}, err
	}
	if ci, err := c.isCIToken(hashToken(rawToken)); err != nil {
		return "", model.Actor{}, err
	} else if ci {
		return "", model.Actor{}, errCIToken
	}
	raw, err := c.createSession(a, ByCredential(a.Name, rawToken), SessionToken, hashToken(rawToken), "")
	return raw, a, err
}

// SessionFromIdentity signs a browser in as an identity (an OIDC sign-in):
// the session ends when the identity is removed.
func (c *Control) SessionFromIdentity(identityID string) (string, model.Actor, error) {
	var a model.Actor
	err := c.db.QueryRow(`SELECT workspace_id, principal, scope FROM identities WHERE id = ?`, identityID).Scan(&a.Workspace, &a.Name, &a.Scope)
	if errors.Is(err, sql.ErrNoRows) {
		return "", model.Actor{}, ErrNotInvited
	}
	if err != nil {
		return "", model.Actor{}, err
	}
	raw, err := c.createSession(a, By{Principal: a.Name, Via: "oidc"}, SessionOIDC, "", identityID)
	return raw, a, err
}

// createSession signs a browser in as a, audited as by.
func (c *Control) createSession(a model.Actor, by By, method, tokenHash, identityID string) (string, error) {
	raw := randID(SessionPrefix, 32)
	now := time.Now()
	err := c.inTx(func(tx *sql.Tx) error {
		// Expired sessions can never authenticate again; drop them here.
		if _, err := tx.Exec(`DELETE FROM sessions WHERE expires_at <= ?`, now.UnixNano()); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO sessions(hash, workspace_id, principal, scope, method, token_hash, identity_id, created_at, last_seen_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			hashToken(raw), a.Workspace, a.Name, a.Scope, method, nullable(tokenHash), nullable(identityID),
			now.UnixNano(), now.UnixNano(), now.Add(SessionTTL).UnixNano()); err != nil {
			return err
		}
		return record(tx, a.Workspace, by, AuditSessionCreated, SessionID(raw), map[string]string{"method": method})
	})
	if err != nil {
		return "", err
	}
	return raw, nil
}

// CredentialBearer is MintOwner's method for a bearer token; a session
// reports its own (SessionToken, SessionOIDC).
const CredentialBearer = "bearer"

// MintOwner says what stands behind a raw credential (a bearer token or a
// session id) and who owns what it mints: for an OIDC sign-in the person;
// for a token, or a browser signed in with one, that token's owner, or
// its principal when it has none (a qt admin token). Whether that
// credential may mint at all is the caller's check (T-169: only an OIDC
// session, unless the server opts in to insecure minting). It records
// nothing: tokens have no lineage. A CI token never mints.
func (c *Control) MintOwner(raw string) (owner, method string, err error) {
	switch {
	case strings.HasPrefix(raw, TokenPrefix):
		var kind string
		err := c.db.QueryRow(`SELECT coalesce(owner, principal), coalesce(kind, '') FROM tokens WHERE hash = ? AND revoked_at IS NULL`, hashToken(raw)).Scan(&owner, &kind)
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", model.Errf(model.CodeUnauthorized, "invalid or revoked token")
		}
		if err != nil {
			return "", "", err
		}
		if kind == TokenCI {
			return "", "", errCIMint
		}
		return owner, CredentialBearer, nil
	case strings.HasPrefix(raw, SessionPrefix):
		var a model.Actor
		var hash string
		var created, seen, exp int64
		h := hashToken(raw)
		err := c.db.QueryRow(liveSessions+` AND s.hash = ?`, time.Now().UnixNano(), h).
			Scan(&hash, &a.Workspace, &a.Name, &a.Scope, &method, &created, &seen, &exp)
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", model.Errf(model.CodeUnauthorized, "session expired or signed out").WithHint("sign in again")
		}
		if err != nil {
			return "", "", err
		}
		owner, err = sessionMintOwner(c.db, h, method, a.Name)
		return owner, method, err
	}
	return "", "", model.Errf(model.CodeUnauthorized, "no credential")
}

// sessionMintOwner is who owns what the session with this hash mints:
// person for an OIDC sign-in, else the owner of the token it signed in
// with, or that token's principal when it has none.
func sessionMintOwner(q interface {
	QueryRow(string, ...any) *sql.Row
}, sessionHash, method, person string) (string, error) {
	if method == SessionOIDC {
		return person, nil
	}
	var owner string
	err := q.QueryRow(`SELECT coalesce(t.owner, t.principal) FROM sessions s JOIN tokens t ON t.hash = s.token_hash WHERE s.hash = ?`, sessionHash).Scan(&owner)
	return owner, err
}

// liveSessions selects the sessions that can still sign in, with the
// principal and scope of their source (pass the time as its one argument).
// A revoked token or a removed person ends a session without deleting it.
const liveSessions = `
	SELECT s.hash, s.workspace_id, coalesce(i.principal, t.principal, s.principal), coalesce(i.scope, t.scope, s.scope),
	       s.method, s.created_at, s.last_seen_at, s.expires_at
	FROM sessions s
	LEFT JOIN tokens t ON t.hash = s.token_hash
	LEFT JOIN identities i ON i.id = s.identity_id
	WHERE s.expires_at > ?
	  AND (s.token_hash IS NULL OR (t.hash IS NOT NULL AND t.revoked_at IS NULL))
	  AND (s.identity_id IS NULL OR i.id IS NOT NULL)`

// AuthenticateSession resolves a session id to an actor, through the same
// cache as tokens. The principal and scope come from the session's source
// (its token or identity), so a revoked token or a removed identity ends
// it, and a changed invite applies within the cache TTL.
func (c *Control) AuthenticateSession(raw string) (model.Actor, error) {
	unauth := model.Errf(model.CodeUnauthorized, "session expired or signed out").WithHint("sign in again")
	if !strings.HasPrefix(raw, SessionPrefix) {
		return model.Actor{}, unauth
	}
	return c.cachedAuth(hashToken(raw), unauth, func(h string) (model.Actor, time.Time, error) {
		var a model.Actor
		var hash, method string
		var created, seen, exp int64
		now := time.Now()
		err := c.db.QueryRow(liveSessions+` AND s.hash = ?`, now.UnixNano(), h).
			Scan(&hash, &a.Workspace, &a.Name, &a.Scope, &method, &created, &seen, &exp)
		if err != nil {
			return a, time.Time{}, err
		}
		if now.Sub(time.Unix(0, seen)) > lastSeenEvery {
			if _, err := c.db.Exec(`UPDATE sessions SET last_seen_at = ? WHERE hash = ?`, now.UnixNano(), h); err != nil {
				return a, time.Time{}, err
			}
		}
		return a, time.Unix(0, exp), nil
	})
}

// Sessions lists the workspace's live sessions, most recently used first.
func (c *Control) Sessions(workspaceID string) ([]SessionInfo, error) {
	rows, err := c.db.Query(liveSessions+` AND s.workspace_id = ? ORDER BY s.last_seen_at DESC`, time.Now().UnixNano(), workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionInfo
	for rows.Next() {
		var s SessionInfo
		var h, ws string
		var sc model.Scope
		var created, seen, exp int64
		if err := rows.Scan(&h, &ws, &s.Principal, &sc, &s.Method, &created, &seen, &exp); err != nil {
			return nil, err
		}
		s.ID = h[:12]
		s.Scope = sc.String()
		s.CreatedAt = time.Unix(0, created).UTC()
		s.LastSeenAt = time.Unix(0, seen).UTC()
		s.ExpiresAt = time.Unix(0, exp).UTC()
		out = append(out, s)
	}
	return out, rows.Err()
}

// RevokeSession ends a session by its listed id (a hex prefix of the
// hash), as by.
func (c *Control) RevokeSession(by By, workspaceID, id string) error {
	id = strings.ToLower(id)
	if len(id) < 8 || len(id) > 64 || strings.Trim(id, "0123456789abcdef") != "" {
		return model.Invalid("session id must be 8-64 hex characters")
	}
	tx, err := c.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM sessions WHERE workspace_id = ? AND substr(hash, 1, ?) = ?`, workspaceID, len(id), id).Scan(&n); err != nil {
		return err
	}
	switch {
	case n == 0:
		return model.NotFound("no session %q", id)
	case n > 1:
		return model.Invalid("session id %q matches %d sessions; use a longer prefix", id, n)
	}
	var h string
	if err := tx.QueryRow(`SELECT hash FROM sessions WHERE workspace_id = ? AND substr(hash, 1, ?) = ?`, workspaceID, len(id), id).Scan(&h); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE hash = ?`, h); err != nil {
		return err
	}
	if err := record(tx, workspaceID, by, AuditSessionRevoked, h[:12], nil); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	c.clearCache()
	return nil
}

// DeleteSession ends the session with this raw id (signing out). Unknown
// ids are not an error, and leave the auth cache alone: signing out needs
// no credential, so clearing it for any id would let anyone flush it (T-209).
func (c *Control) DeleteSession(raw string) error {
	if !strings.HasPrefix(raw, SessionPrefix) {
		return nil
	}
	res, err := c.db.Exec(`DELETE FROM sessions WHERE hash = ?`, hashToken(raw))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		c.clearCache()
	}
	return nil
}
