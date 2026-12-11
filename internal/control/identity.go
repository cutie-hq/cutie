package control

import (
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cutie-hq/cutie/internal/model"
)

// Identity is a person invited to sign in through OIDC: an email, and the
// principal and scope they act with in one workspace.
type Identity struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	// Name is their display name from the ID token's name claim, refreshed
	// at each sign-in; absent until a sign-in carries one.
	Name      string    `json:"name,omitempty"`
	Principal string    `json:"principal"`
	Scope     string    `json:"scope" enum:"read,write,admin"`
	CreatedAt time.Time `json:"created_at"`
	// BoundAt is when they first signed in; absent while the invite is pending.
	BoundAt *time.Time `json:"bound_at,omitempty"`
}

// ErrNotInvited: the provider vouched for someone no invite matches.
var ErrNotInvited = errors.New("not invited")

// CheckInvite reports whether email can be invited: it has an email's
// shape and isn't invited already (an email is in one workspace). The
// invite handler runs it before the member event, so a refused invite adds
// nobody.
func (c *Control) CheckInvite(email string) error {
	email, err := normEmail(email)
	if err != nil {
		return err
	}
	var one int
	err = c.db.QueryRow(`SELECT 1 FROM identities WHERE email = ?`, email).Scan(&one)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err == nil:
		return model.Invalid("%s is already invited", email)
	}
	return err
}

// normEmail checks and lowercases an email. Only the shape is checked: the
// provider vouches for the address at sign-in.
func normEmail(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	at := strings.IndexByte(s, '@')
	if len(s) > 254 || at < 1 || at == len(s)-1 || strings.ContainsAny(s, " \t\r\n") {
		return "", model.Invalid("%q is not an email address", s)
	}
	return s, nil
}

// CreateIdentity invites email to sign in as principal with scope, as by.
// The audit row names the principal and the invite, never the email.
func (c *Control) CreateIdentity(by By, workspaceID, email, principal string, scope model.Scope) (*Identity, error) {
	email, err := normEmail(email)
	if err != nil {
		return nil, err
	}
	if err := ValidPrincipal(principal); err != nil {
		return nil, err
	}
	if scope < model.ScopeRead || scope > model.ScopeAdmin {
		return nil, model.Invalid("invalid scope")
	}
	if _, err := c.Workspace(workspaceID); err != nil {
		return nil, err
	}
	id := &Identity{ID: randID("idn_", 9), Email: email, Principal: principal, Scope: scope.String(), CreatedAt: time.Now().UTC()}
	err = c.inTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO identities(id, workspace_id, email, principal, scope, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			id.ID, workspaceID, email, principal, scope, id.CreatedAt.UnixNano()); err != nil {
			return err
		}
		return record(tx, workspaceID, by, AuditMemberInvited, principal, map[string]string{"identity": id.ID, "scope": id.Scope})
	})
	switch {
	case err == nil:
		return id, nil
	case strings.Contains(err.Error(), "identities.email"):
		return nil, model.Invalid("%s is already invited", email)
	case strings.Contains(err.Error(), "identities.workspace_id"):
		return nil, model.Invalid("%s is already someone's principal here", principal).WithHint("pick another principal name")
	}
	return nil, err
}

// Identities lists the workspace's invites, bound or pending.
func (c *Control) Identities(workspaceID string) ([]Identity, error) {
	rows, err := c.db.Query(`SELECT id, email, COALESCE(name, ''), principal, scope, created_at, bound_at FROM identities WHERE workspace_id = ? ORDER BY created_at`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Identity
	for rows.Next() {
		var id Identity
		var sc model.Scope
		var at int64
		var bound sql.NullInt64
		if err := rows.Scan(&id.ID, &id.Email, &id.Name, &id.Principal, &sc, &at, &bound); err != nil {
			return nil, err
		}
		id.Scope = sc.String()
		id.CreatedAt = time.Unix(0, at).UTC()
		if bound.Valid {
			t := time.Unix(0, bound.Int64).UTC()
			id.BoundAt = &t
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// IdentityPrincipal is the principal invite id acts as.
func (c *Control) IdentityPrincipal(workspaceID, id string) (string, error) {
	var principal string
	err := c.db.QueryRow(`SELECT principal FROM identities WHERE id = ? AND workspace_id = ?`, id, workspaceID).Scan(&principal)
	if errors.Is(err, sql.ErrNoRows) {
		return "", model.NotFound("no identity %q", id)
	}
	return principal, err
}

// RemoveMember takes away every credential that acts as principal in the
// workspace, in one transaction: their invite, their sessions, every token
// with that principal (owned or not) and every token they own, and the CI
// policies acting as them. Revoked tokens stay listed. It is the
// control-DB half of removing a member, run before the member.removed
// event, so an interruption leaves a member without credentials (T-129).
// Revoking a token someone owns also revokes service tokens they minted
// for another principal; the service layer removes such a principal when
// that was its last credential (Uncredentialed). changed reports whether
// anything was deleted or revoked; only then is the removal audited, as by
// (a retry that finds nothing left writes no row).
func (c *Control) RemoveMember(by By, workspaceID, principal string) (changed bool, err error) {
	tx, err := c.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	n, err := removeCredentials(tx, workspaceID, principal)
	if err != nil {
		return false, err
	}
	if n.total() > 0 {
		if err := record(tx, workspaceID, by, AuditMemberRemoved, principal, map[string]string{
			"sessions": count(n.sessions), "tokens": count(n.tokens), "invites": count(n.invites), "ci_policies": count(n.policies),
		}); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	c.clearCache()
	return n.total() > 0, nil
}

// CredentialedAfterRemoving is CredentialedPrincipals as it would stand
// after RemoveMember(principal): the same statements, rolled back. It
// names, before anything changes, a principal whose last credential would
// go with principal's (a service principal they minted the only token of).
func (c *Control) CredentialedAfterRemoving(workspaceID, principal string) ([]string, error) {
	tx, err := c.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := removeCredentials(tx, workspaceID, principal); err != nil {
		return nil, err
	}
	return principals(tx, credentialedSQL, workspaceID)
}

// removed counts what removeCredentials deleted or revoked directly.
type removed struct{ sessions, tokens, invites, policies int64 }

func (r removed) total() int64 { return r.sessions + r.tokens + r.invites + r.policies }

// removeCredentials is RemoveMember's work in tx.
func removeCredentials(tx *sql.Tx, workspaceID, principal string) (n removed, err error) {
	now := time.Now().UnixNano()
	for _, q := range []struct {
		sql  string
		args []any
		n    *int64
	}{
		{`DELETE FROM sessions WHERE workspace_id = ? AND (principal = ? OR identity_id IN (SELECT id FROM identities WHERE workspace_id = ? AND principal = ?))`,
			[]any{workspaceID, principal, workspaceID, principal}, &n.sessions},
		{`UPDATE tokens SET revoked_at = ? WHERE workspace_id = ? AND (principal = ? OR owner = ?) AND revoked_at IS NULL`,
			[]any{now, workspaceID, principal, principal}, &n.tokens},
		{`DELETE FROM identities WHERE workspace_id = ? AND principal = ?`, []any{workspaceID, principal}, &n.invites},
		// A CI policy acting as them would mint them new tokens.
		{`DELETE FROM ci_policies WHERE workspace_id = ? AND principal = ?`, []any{workspaceID, principal}, &n.policies},
	} {
		res, err := tx.Exec(q.sql, q.args...)
		if err != nil {
			return removed{}, err
		}
		*q.n, _ = res.RowsAffected()
	}
	return n, nil
}

// CredentialedPrincipals lists the principals that hold an invite, an
// unrevoked token or a CI policy in the workspace, sorted. The load-time membership sync
// adds any of them who isn't a current member.
func (c *Control) CredentialedPrincipals(workspaceID string) ([]string, error) {
	return principals(c.db, credentialedSQL, workspaceID)
}

const credentialedSQL = `SELECT principal FROM identities WHERE workspace_id = ?1
		UNION SELECT principal FROM tokens WHERE workspace_id = ?1 AND revoked_at IS NULL
		UNION SELECT principal FROM ci_policies WHERE workspace_id = ?1 ORDER BY 1`

// Uncredentialed returns the principals among those given that no longer
// hold a credential (CredentialedPrincipals) in the workspace. Taken
// before and after a revoke, it names the principals the revoke left with
// none, however it reached them: the token itself, a CI policy, a removed
// member's tokens.
func (c *Control) Uncredentialed(workspaceID string, among []string) ([]string, error) {
	if len(among) == 0 {
		return nil, nil
	}
	live, err := c.CredentialedPrincipals(workspaceID)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range among {
		if !slices.Contains(live, p) {
			out = append(out, p)
		}
	}
	return out, nil
}

// AdminPrincipals lists the principals with an admin credential in the
// workspace (an invite or an unrevoked token), sorted. With except, it is
// the admins left after removing that member: their invite, tokens acting
// as them and tokens they own don't count.
func (c *Control) AdminPrincipals(workspaceID, except string) ([]string, error) {
	return principals(c.db, `SELECT principal FROM identities WHERE workspace_id = ?1 AND scope = ?2 AND principal <> ?3
		UNION SELECT principal FROM tokens WHERE workspace_id = ?1 AND scope = ?2 AND revoked_at IS NULL
		  AND principal <> ?3 AND (owner IS NULL OR owner <> ?3) ORDER BY 1`,
		workspaceID, model.ScopeAdmin, except)
}

func principals(db interface {
	Query(string, ...any) (*sql.Rows, error)
}, q string, args ...any) ([]string, error) {
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ResolveIdentity maps a verified sign-in to its identity. A bound
// identity matches on (issuer, subject) alone, so an email change at the
// provider keeps working. Otherwise the first sign-in with an invited,
// verified email binds it; an email whose invite is bound to another
// subject is not invited. name is the ID token's name claim: stored when
// present and different from the stored one, so a rename at the provider
// shows up and an unchanged sign-in writes nothing.
func (c *Control) ResolveIdentity(issuer, subject, email, name string, verified bool) (identityID string, err error) {
	if issuer == "" || subject == "" {
		return "", ErrNotInvited
	}
	name = normName(name)
	tx, err := c.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var stored string
	err = tx.QueryRow(`SELECT id, COALESCE(name, '') FROM identities WHERE issuer = ? AND subject = ?`, issuer, subject).Scan(&identityID, &stored)
	if err == nil {
		if name == "" || name == stored {
			return identityID, nil
		}
		if _, err := tx.Exec(`UPDATE identities SET name = ? WHERE id = ?`, name, identityID); err != nil {
			return "", err
		}
		return identityID, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	email, eerr := normEmail(email)
	if !verified || eerr != nil {
		return "", ErrNotInvited
	}
	var workspaceID, principal string
	err = tx.QueryRow(`SELECT id, workspace_id, principal FROM identities WHERE email = ? AND subject IS NULL`, email).Scan(&identityID, &workspaceID, &principal)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotInvited
	}
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(`UPDATE identities SET issuer = ?, subject = ?, bound_at = ?, name = COALESCE(NULLIF(?, ''), name) WHERE id = ?`,
		issuer, subject, time.Now().UnixNano(), name, identityID); err != nil {
		return "", err
	}
	if err := record(tx, workspaceID, By{Principal: principal, Via: "oidc"}, AuditIdentityLinked, principal,
		map[string]string{"identity": identityID, "issuer": issuer}); err != nil {
		return "", err
	}
	return identityID, tx.Commit()
}

// maxNameLen caps a stored display name, in bytes, so a provider can't
// store an unbounded string.
const maxNameLen = 128

// normName trims a name claim and caps it at maxNameLen bytes, cutting on a
// rune boundary.
func normName(s string) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	if len(s) <= maxNameLen {
		return s
	}
	cut := maxNameLen
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimSpace(s[:cut])
}
