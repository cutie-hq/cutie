package control

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

// Identity is a person invited to sign in through OIDC: an email, and the
// principal and scope they act with in one workspace.
type Identity struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Principal string    `json:"principal"`
	Scope     string    `json:"scope" enum:"read,write,admin"`
	CreatedAt time.Time `json:"created_at"`
	// BoundAt is when they first signed in; absent while the invite is pending.
	BoundAt *time.Time `json:"bound_at,omitempty"`
}

// ErrNotInvited: the provider vouched for someone no invite matches.
var ErrNotInvited = errors.New("not invited")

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

// CreateIdentity invites email to sign in as principal with scope.
func (c *Control) CreateIdentity(workspaceID, email, principal string, scope model.Scope) (*Identity, error) {
	email, err := normEmail(email)
	if err != nil {
		return nil, err
	}
	if err := ValidName(principal); err != nil {
		return nil, err
	}
	if scope < model.ScopeRead || scope > model.ScopeAdmin {
		return nil, model.Invalid("invalid scope")
	}
	if _, err := c.Workspace(workspaceID); err != nil {
		return nil, err
	}
	id := &Identity{ID: randID("idn_", 9), Email: email, Principal: principal, Scope: scope.String(), CreatedAt: time.Now().UTC()}
	_, err = c.db.Exec(`INSERT INTO identities(id, workspace_id, email, principal, scope, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id.ID, workspaceID, email, principal, scope, id.CreatedAt.UnixNano())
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
	rows, err := c.db.Query(`SELECT id, email, principal, scope, created_at, bound_at FROM identities WHERE workspace_id = ? ORDER BY created_at`, workspaceID)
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
		if err := rows.Scan(&id.ID, &id.Email, &id.Principal, &sc, &at, &bound); err != nil {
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

// DeleteIdentity removes a person: their invite, their sessions, and the
// tokens they own and those minted with them (revoked, so the list keeps
// them). Tokens without an owner are left alone even when they share the
// principal.
func (c *Control) DeleteIdentity(workspaceID, id string) error {
	tx, err := c.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var principal string
	err = tx.QueryRow(`SELECT principal FROM identities WHERE id = ? AND workspace_id = ?`, id, workspaceID).Scan(&principal)
	if errors.Is(err, sql.ErrNoRows) {
		return model.NotFound("no identity %q", id)
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE identity_id = ?`, id); err != nil {
		return err
	}
	now := time.Now().UnixNano()
	if _, err := tx.Exec(`UPDATE tokens SET revoked_at = ? WHERE workspace_id = ? AND owner = ? AND revoked_at IS NULL`,
		now, workspaceID, principal); err != nil {
		return err
	}
	if err := revokeMinted(tx, now); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM identities WHERE id = ?`, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	c.clearCache()
	return nil
}

// ResolveIdentity maps a verified sign-in to its identity. A bound
// identity matches on (issuer, subject) alone, so an email change at the
// provider keeps working. Otherwise the first sign-in with an invited,
// verified email binds it; an email whose invite is bound to another
// subject is not invited.
func (c *Control) ResolveIdentity(issuer, subject, email string, verified bool) (identityID string, err error) {
	if issuer == "" || subject == "" {
		return "", ErrNotInvited
	}
	tx, err := c.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	err = tx.QueryRow(`SELECT id FROM identities WHERE issuer = ? AND subject = ?`, issuer, subject).Scan(&identityID)
	if err == nil {
		return identityID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	email, eerr := normEmail(email)
	if !verified || eerr != nil {
		return "", ErrNotInvited
	}
	err = tx.QueryRow(`SELECT id FROM identities WHERE email = ? AND subject IS NULL`, email).Scan(&identityID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotInvited
	}
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(`UPDATE identities SET issuer = ?, subject = ?, bound_at = ? WHERE id = ?`,
		issuer, subject, time.Now().UnixNano(), identityID); err != nil {
		return "", err
	}
	return identityID, tx.Commit()
}
