package control

import (
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

// The audit log (T-185): every control-plane change writes one row in the
// same transaction, so a change without its row can't commit. Rows carry
// ids and names only: never a raw token, session id, code or an invitee's
// email.

// By is who made a change: a principal and the credential they used.
type By struct {
	// Principal is "" for the server's own tools (qt admin).
	Principal string
	// Via names the credential by its listed id, never its secret:
	// token:<id>, session:<id>, qt admin, ci:<policy>, oidc, oauth:<client>.
	Via string
}

// ServerAdmin is the server's own tools (qt admin), run on the data
// directory: no principal.
var ServerAdmin = By{Via: "qt admin"}

// ByCredential is principal acting through the raw credential a request
// came with: a bearer token (token:<id>) or a browser session
// (session:<id>), each by its listed id.
func ByCredential(principal, raw string) By {
	switch {
	case strings.HasPrefix(raw, TokenPrefix):
		return By{Principal: principal, Via: "token:" + hashToken(raw)[:12]}
	case strings.HasPrefix(raw, SessionPrefix):
		return By{Principal: principal, Via: "session:" + SessionID(raw)}
	}
	return By{Principal: principal, Via: "local"}
}

// Audit actions.
const (
	AuditWorkspaceCreated = "workspace.created"
	AuditTokenMinted      = "token.minted"
	AuditTokenRotated     = "token.rotated"
	AuditTokenRevoked     = "token.revoked"
	AuditMemberInvited    = "member.invited"
	AuditIdentityLinked   = "identity.linked"
	AuditMemberRemoved    = "member.removed"
	AuditSessionCreated   = "session.created"
	AuditSessionRevoked   = "session.revoked"
	AuditDeviceApproved   = "device.approved"
	AuditOAuthApproved    = "oauth.approved"
	AuditCIPolicyAdded    = "ci_policy.added"
	AuditCIPolicyRemoved  = "ci_policy.removed"
)

// auditActions is every action, for checking a filter.
var auditActions = []string{AuditWorkspaceCreated, AuditTokenMinted, AuditTokenRotated, AuditTokenRevoked, AuditMemberInvited,
	AuditIdentityLinked, AuditMemberRemoved, AuditSessionCreated, AuditSessionRevoked, AuditDeviceApproved,
	AuditOAuthApproved, AuditCIPolicyAdded, AuditCIPolicyRemoved}

// AuditEntry is one audit row as the admin API shows it.
type AuditEntry struct {
	Seq uint64    `json:"seq"`
	At  time.Time `json:"at"`
	// Actor is the principal; absent for the server's own tools (qt admin).
	Actor  string `json:"actor,omitempty"`
	Via    string `json:"via" jsonschema:"the credential by its listed id: token:<id>, session:<id>, qt admin, ci:<policy>, oidc or oauth:<client>"`
	Action string `json:"action" enum:"workspace.created,token.minted,token.rotated,token.revoked,member.invited,identity.linked,member.removed,session.created,session.revoked,device.approved,oauth.approved,ci_policy.added,ci_policy.removed"`
	// Target is what changed: a token, session or policy id, a principal,
	// a client id or a device.
	Target string            `json:"target,omitempty"`
	Detail map[string]string `json:"detail,omitempty"`
}

// record appends an audit row in q, the transaction making the change.
// Empty detail values are dropped.
func record(q execer, workspaceID string, by By, action, target string, detail map[string]string) error {
	var d any
	for k, v := range detail {
		if v == "" {
			delete(detail, k)
		}
	}
	if len(detail) > 0 {
		b, err := json.Marshal(detail)
		if err != nil {
			return err
		}
		d = string(b)
	}
	_, err := q.Exec(`INSERT INTO audit(workspace_id, at, actor, via, action, target, detail) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		workspaceID, time.Now().UnixNano(), nullable(by.Principal), by.Via, action, nullable(target), d)
	return err
}

// count renders a number for an audit detail, "" (dropped) for zero.
func count(n int64) string {
	if n == 0 {
		return ""
	}
	return strconv.FormatInt(n, 10)
}

// AuditFilter narrows an audit read. Zero values don't filter.
type AuditFilter struct {
	Actor   string
	Actions []string
	Since   time.Time
	// Before returns only rows older than this seq (the previous page's
	// next cursor).
	Before uint64
	Limit  int
}

// Audit reads the workspace's audit log newest first. next is the cursor
// of the following page, 0 on the last. An unknown action is invalid, so a
// typo never reads as "nothing happened".
func (c *Control) Audit(workspaceID string, f AuditFilter) (out []AuditEntry, next uint64, err error) {
	for _, a := range f.Actions {
		if !slices.Contains(auditActions, a) {
			return nil, 0, model.Invalid("unknown action %q", a).WithHint("actions: " + strings.Join(auditActions, ", "))
		}
	}
	where := []string{"workspace_id = ?"}
	args := []any{workspaceID}
	if f.Actor != "" {
		where = append(where, "actor = ?")
		args = append(args, f.Actor)
	}
	if len(f.Actions) > 0 {
		where = append(where, "action IN (?"+strings.Repeat(", ?", len(f.Actions)-1)+")")
		for _, a := range f.Actions {
			args = append(args, a)
		}
	}
	if !f.Since.IsZero() {
		where = append(where, "at >= ?")
		args = append(args, f.Since.UnixNano())
	}
	if f.Before > 0 {
		where = append(where, "seq < ?")
		args = append(args, f.Before)
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	rows, err := c.db.Query(`SELECT seq, at, coalesce(actor, ''), via, action, coalesce(target, ''), coalesce(detail, '')
		FROM audit WHERE `+strings.Join(where, " AND ")+` ORDER BY seq DESC LIMIT ?`, append(args, limit+1)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var e AuditEntry
		var at int64
		var detail string
		if err := rows.Scan(&e.Seq, &at, &e.Actor, &e.Via, &e.Action, &e.Target, &detail); err != nil {
			return nil, 0, err
		}
		e.At = time.Unix(0, at).UTC()
		if detail != "" {
			if err := json.Unmarshal([]byte(detail), &e.Detail); err != nil {
				return nil, 0, err
			}
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(out) > limit {
		out = out[:limit]
		next = out[limit-1].Seq
	}
	return out, next, nil
}

// inTx runs fn in a transaction and commits it.
func (c *Control) inTx(fn func(tx *sql.Tx) error) error {
	tx, err := c.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}
