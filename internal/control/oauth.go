package control

import (
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

// MCP OAuth (T-117): qt is the authorization server for URL-only MCP
// clients (claude.ai connectors). A client registers itself (RFC 7591),
// the person approves it in the web UI signed in, and the client trades
// the code for an ordinary owned token (authorization code + PKCE S256).
// The protocol checks live in api/oauth.go; this file keeps the state.

// TokenOAuth is the kind of a token issued to an MCP client.
const TokenOAuth = "oauth"

// idleLapses: tokens of this kind stop working after DeviceIdleTTL unused.
func idleLapses(kind string) bool { return kind == TokenDevice || kind == TokenOAuth }

// OAuthCodeTTL is how long an authorization code can be exchanged. A var
// so tests can shorten it.
var OAuthCodeTTL = 2 * time.Minute

// OAuth error codes (RFC 6749 §5.2), the token endpoint's answers.
const (
	OAuthInvalidGrant  = "invalid_grant"
	OAuthInvalidClient = "invalid_client"
)

// OAuthClient is a registered MCP client. Its id is public; it has no
// secret (a public client: PKCE protects the code).
type OAuthClient struct {
	ID           string
	Name         string
	RedirectURIs []string
	CreatedAt    time.Time
}

// MaxUnapprovedOAuthClients caps the registrations never approved (T-208).
// Registration is open and writes a row, so without a cap a flood grows the
// system DB without limit. The DeviceIdleTTL purge can't be shortened to
// bound them (see RegisterOAuthClient), so they are capped by count: at
// the cap the oldest unapproved ones go. Approved clients are never
// counted or dropped.
const MaxUnapprovedOAuthClients = 10_000

// RegisterOAuthClient registers a client (the caller validated name and
// redirect URIs). Registration is open, so registrations never approved
// within DeviceIdleTTL are dropped here, and past MaxUnapprovedOAuthClients
// the oldest unapproved ones are. Approved ones are kept: clients such as
// Claude Code keep their client id and send it on every later sign-in
// (after a revocation, or an abandoned first try), and one that is gone
// can't sign in again until the person clears the client's saved sign-in.
func (c *Control) RegisterOAuthClient(name string, redirectURIs []string) (*OAuthClient, error) {
	now := time.Now()
	uris, err := json.Marshal(redirectURIs)
	if err != nil {
		return nil, err
	}
	cl := &OAuthClient{ID: randID("cc_", 18), Name: name, RedirectURIs: redirectURIs, CreatedAt: now.UTC()}
	// One transaction (writers are serialised), so the cap is exact.
	err = c.inTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM oauth_clients WHERE used_at IS NULL AND created_at < ?`,
			now.Add(-DeviceIdleTTL).UnixNano()); err != nil {
			return err
		}
		n, err := countRows(tx, `SELECT count(*) FROM oauth_clients WHERE used_at IS NULL`)
		if err != nil {
			return err
		}
		// An unapproved client has no codes (a code is issued at approval),
		// so nothing refers to the ones dropped here.
		if n >= MaxUnapprovedOAuthClients {
			if _, err := tx.Exec(`DELETE FROM oauth_clients WHERE id IN
				(SELECT id FROM oauth_clients WHERE used_at IS NULL ORDER BY created_at, rowid LIMIT ?)`,
				n-MaxUnapprovedOAuthClients+1); err != nil {
				return err
			}
		}
		_, err = tx.Exec(`INSERT INTO oauth_clients(id, name, redirect_uris, created_at) VALUES (?, ?, ?, ?)`,
			cl.ID, name, string(uris), now.UnixNano())
		return err
	})
	if err != nil {
		return nil, err
	}
	return cl, nil
}

// OAuthClientByID looks up a registered client.
func (c *Control) OAuthClientByID(id string) (*OAuthClient, error) {
	var cl OAuthClient
	var uris string
	var at int64
	err := c.db.QueryRow(`SELECT id, name, redirect_uris, created_at FROM oauth_clients WHERE id = ?`, id).Scan(&cl.ID, &cl.Name, &uris, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.NotFound("no client %q", id)
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(uris), &cl.RedirectURIs); err != nil {
		return nil, err
	}
	cl.CreatedAt = time.Unix(0, at).UTC()
	return &cl, nil
}

// OAuthGrant is what an approval grants: the code is bound to the client,
// its redirect URI and PKCE challenge, and the token gets scope and name.
type OAuthGrant struct {
	ClientID, RedirectURI, Challenge string
	Scope                            model.Scope
	// Name labels the token, e.g. "Claude (claude.ai)".
	Name string
}

// IssueOAuthCode records an approval by the browser session sessionRaw
// (by, in workspace; the caller checked it may grant g.Scope) and returns
// the code, raw, once. The token is minted at the exchange, as whoever that
// session is then.
func (c *Control) IssueOAuthCode(by By, workspaceID string, g OAuthGrant, sessionRaw string) (string, error) {
	now := time.Now()
	code := randID("co_", 32)
	err := c.inTx(func(tx *sql.Tx) error {
		// An hour past expiry, a code can no longer be replayed to revoke its
		// token; drop it.
		if _, err := tx.Exec(`DELETE FROM oauth_codes WHERE expires_at <= ?`, now.Add(-time.Hour).UnixNano()); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO oauth_codes(hash, client_id, redirect_uri, challenge, scope, name, session_hash, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			hashToken(code), g.ClientID, g.RedirectURI, g.Challenge, g.Scope, g.Name, hashToken(sessionRaw), now.Add(OAuthCodeTTL).UnixNano()); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE oauth_clients SET used_at = ? WHERE id = ?`, now.UnixNano(), g.ClientID); err != nil {
			return err
		}
		var client string
		if err := tx.QueryRow(`SELECT name FROM oauth_clients WHERE id = ?`, g.ClientID).Scan(&client); err != nil {
			return err
		}
		return record(tx, workspaceID, by, AuditOAuthApproved, g.ClientID, map[string]string{"client": client, "scope": g.Scope.String(), "name": g.Name})
	})
	if err != nil {
		return "", err
	}
	return code, nil
}

// pkceOK checks a PKCE S256 verifier against the challenge (RFC 7636
// §4.6), in constant time.
func pkceOK(verifier, challenge string) bool {
	sum := sha256.Sum256([]byte(verifier))
	return subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(challenge)) == 1
}

func invalidGrant(f string, a ...any) error { return model.Errf(OAuthInvalidGrant, f, a...) }

// ExchangeOAuthCode trades a code for a token: acting as the approving
// session's person and owned as sessionMintOwner says, named and scoped as
// approved (capped at their scope now). It returns the token raw, once.
// Errors carry OAuthInvalidGrant. A code works once; presenting it again revokes the token it minted (OAuth 2.1
// §4.1.3), and any mismatch burns it.
func (c *Control) ExchangeOAuthCode(code, clientID, redirectURI, verifier string) (string, *TokenInfo, error) {
	h := hashToken(code)
	tx, err := c.db.Begin()
	if err != nil {
		return "", nil, err
	}
	defer tx.Rollback()
	var cl, redirect, challenge, name, sess string
	var scope model.Scope
	var exp int64
	var minted sql.NullString
	err = tx.QueryRow(`SELECT client_id, redirect_uri, challenge, scope, name, session_hash, expires_at, token_hash FROM oauth_codes WHERE hash = ?`, h).
		Scan(&cl, &redirect, &challenge, &scope, &name, &sess, &exp, &minted)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, invalidGrant("unknown or expired code")
	}
	if err != nil {
		return "", nil, err
	}
	now := time.Now()
	// burn ends the code and commits, then returns e.
	burn := func(e error) (string, *TokenInfo, error) {
		if _, err := tx.Exec(`DELETE FROM oauth_codes WHERE hash = ?`, h); err != nil {
			return "", nil, err
		}
		if err := tx.Commit(); err != nil {
			return "", nil, err
		}
		return "", nil, e
	}
	if minted.Valid {
		res, err := tx.Exec(`UPDATE tokens SET revoked_at = ? WHERE hash = ? AND revoked_at IS NULL`, now.UnixNano(), minted.String)
		if err != nil {
			return "", nil, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			var ws string
			if err := tx.QueryRow(`SELECT workspace_id FROM tokens WHERE hash = ?`, minted.String).Scan(&ws); err != nil {
				return "", nil, err
			}
			if err := record(tx, ws, By{Via: "oauth:" + cl}, AuditTokenRevoked, minted.String[:12], map[string]string{"reason": "code replayed"}); err != nil {
				return "", nil, err
			}
		}
		if _, _, err := burn(nil); err != nil {
			return "", nil, err
		}
		c.clearCache()
		return "", nil, invalidGrant("this code was already used; the token it gave is now revoked")
	}
	switch {
	case now.UnixNano() >= exp:
		return burn(invalidGrant("the code expired"))
	case clientID != cl:
		return burn(invalidGrant("the code was issued to another client"))
	case redirectURI != redirect:
		return burn(invalidGrant("redirect_uri differs from the authorization request's"))
	case !pkceOK(verifier, challenge):
		return burn(invalidGrant("code_verifier does not match the code_challenge"))
	}
	// Mint as whoever the approving session is now: one that has ended
	// (signed out, revoked, its token or person removed) grants nothing.
	var a model.Actor
	var sh, method string
	var created, seen, sexp int64
	err = tx.QueryRow(liveSessions+` AND s.hash = ?`, now.UnixNano(), sess).
		Scan(&sh, &a.Workspace, &a.Name, &a.Scope, &method, &created, &seen, &sexp)
	if errors.Is(err, sql.ErrNoRows) {
		return burn(invalidGrant("the browser sign-in that approved this has ended"))
	}
	if err != nil {
		return "", nil, err
	}
	owner, err := sessionMintOwner(tx, sess, method, a.Name)
	if err != nil {
		return "", nil, err
	}
	raw, ti, err := insertToken(tx, a.Workspace, a.Name, min(scope, a.Scope), owner, name, TokenOAuth)
	if err != nil {
		return "", nil, err
	}
	if err := record(tx, a.Workspace, By{Principal: a.Name, Via: "session:" + sh[:12]}, AuditTokenMinted, ti.ID,
		mintedDetail(ti, TokenOAuth, map[string]string{"client": cl})); err != nil {
		return "", nil, err
	}
	if _, err := tx.Exec(`UPDATE oauth_codes SET token_hash = ? WHERE hash = ?`, hashToken(raw), h); err != nil {
		return "", nil, err
	}
	if err := tx.Commit(); err != nil {
		return "", nil, err
	}
	return raw, ti, nil
}
