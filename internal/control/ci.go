package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

// CI trust (T-133): an admin registers a policy trusting a CI provider's
// OIDC tokens (issuer, audience, subject and claim globs); a job whose
// token matches exchanges it for a short-lived token acting as the
// policy's principal. The API layer verifies the JWT; this file stores
// policies and mints the tokens.

// TokenCI is the kind of a token exchanged for a CI job's OIDC token. It
// stops working at expires_at, can't be refreshed, can't mint tokens or
// open a browser session, and is left out of token listings.
const TokenCI = "ci"

// CITokenTTL is a CI token's fixed lifetime: about one job. A var so tests
// can shorten it.
var CITokenTTL = 15 * time.Minute

// Policy limits.
const (
	maxPolicyField  = 512
	maxPolicyClaims = 16
)

// CIPolicy is a trust policy as the admin API shows it.
type CIPolicy struct {
	ID       string `json:"id"`
	Issuer   string `json:"issuer"`
	Audience string `json:"audience"`
	Subject  string `json:"subject" jsonschema:"glob over the token's sub claim; * matches any run of characters"`
	// Claims are further string claims the token must match, each a glob.
	Claims    map[string]string `json:"claims,omitempty"`
	Scope     string            `json:"scope" enum:"read,write"`
	Principal string            `json:"principal" jsonschema:"who the CI job acts as"`
	CreatedBy string            `json:"created_by,omitempty"`
	CreatedAt time.Time         `json:"created_at"`

	// Workspace is the policy's workspace (internal: matching spans
	// workspaces).
	Workspace string `json:"-"`
}

// CheckPolicy validates a policy's fields (not the issuer allowlist,
// which is the server's).
func CheckPolicy(p *CIPolicy) (model.Scope, error) {
	u, err := url.Parse(p.Issuer)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return 0, model.Invalid("issuer must be an http(s) URL, e.g. https://gitlab.com")
	}
	for _, f := range []struct{ name, v string }{{"issuer", p.Issuer}, {"audience", p.Audience}, {"subject", p.Subject}} {
		if strings.TrimSpace(f.v) == "" || len(f.v) > maxPolicyField {
			return 0, model.Invalid("%s must be 1-%d bytes", f.name, maxPolicyField)
		}
	}
	if strings.Trim(p.Subject, "*") == "" {
		return 0, model.Invalid("subject %q would match every job of the issuer", p.Subject).
			WithHint("name the project and branch, e.g. project_path:group/repo:ref_type:branch:ref:main or repo:owner/repo:ref:refs/heads/main")
	}
	if err := CheckSubject(p.Subject, p.Claims); err != nil {
		return 0, err
	}
	if len(p.Claims) > maxPolicyClaims {
		return 0, model.Invalid("at most %d claims", maxPolicyClaims)
	}
	for k, v := range p.Claims {
		if k == "" || len(k) > 64 || len(v) > maxPolicyField {
			return 0, model.Invalid("claim %q: names are 1-64 bytes, globs at most %d", k, maxPolicyField)
		}
		switch k {
		case "iss", "aud", "sub", "exp", "iat", "nbf":
			return 0, model.Invalid("claim %q is checked by its own field", k).WithHint("use issuer, audience or subject")
		}
	}
	sc, err := model.ParseScope(p.Scope)
	if err != nil {
		return 0, err
	}
	if sc > model.ScopeWrite {
		return 0, model.Invalid("a CI policy grants read or write, never admin")
	}
	if err := ValidPrincipal(p.Principal); err != nil {
		return 0, err
	}
	return sc, nil
}

// pinClaims name a token's namespace or project (GitLab, GitHub). A
// literal one pins a policy to it whatever its subject says.
var pinClaims = []string{"namespace_path", "project_path", "repository_owner", "repository"}

// CheckSubject refuses a subject that would trust projects outside one
// namespace (T-136). On a shared issuer anyone gets a validly signed token
// with any audience, so the subject is the boundary, and * crosses / and
// :. The namespace (GitLab's top-level group or user, GitHub's owner) must
// be literal and end at a literal /; anything after it may be a glob,
// since only members create projects in a namespace and forks live in the
// forker's. A literal pin claim stands in for the rule.
func CheckSubject(subject string, claims map[string]string) error {
	for _, k := range pinClaims {
		if v, ok := claims[k]; ok && v != "" && !strings.Contains(v, "*") {
			return nil
		}
	}
	for _, sh := range []struct{ prefix, example, pin string }{
		{"project_path:", "project_path:mygroup/*:ref_type:branch:ref:main", "namespace_path=mygroup"},
		{"repo:", "repo:myorg/*:ref:refs/heads/main", "repository_owner=myorg"},
	} {
		rest, ok := strings.CutPrefix(subject, sh.prefix)
		if !ok {
			continue
		}
		if i := strings.IndexAny(rest, "*/"); i > 0 && rest[i] == '/' {
			return nil
		}
		return model.Invalid("subject %q must name its namespace literally, ending at a /", subject).
			WithHint("e.g. " + sh.example + " (or pin it with --claim " + sh.pin + ")")
	}
	return model.Invalid("subject %q isn't a GitLab (project_path:…) or GitHub (repo:…) subject", subject).
		WithHint("e.g. project_path:mygroup/*:ref_type:branch:ref:main or repo:myorg/*:ref:refs/heads/main, the namespace literal (or pin it with --claim namespace_path=… or repository_owner=…)")
}

// CreatePolicy stores a trust policy in the workspace, created by an admin.
// The caller makes the principal a member first.
func (c *Control) CreatePolicy(by By, workspaceID string, p CIPolicy) (*CIPolicy, error) {
	sc, err := CheckPolicy(&p)
	if err != nil {
		return nil, err
	}
	if p.Claims == nil {
		p.Claims = map[string]string{}
	}
	claims, err := json.Marshal(p.Claims)
	if err != nil {
		return nil, err
	}
	p.ID, p.Scope, p.CreatedBy, p.Workspace = randID("cp_", 9), sc.String(), by.Principal, workspaceID
	p.CreatedAt = time.Now().UTC()
	err = c.inTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO ci_policies(id, workspace_id, issuer, audience, subject, claims, scope, principal, created_by, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			p.ID, workspaceID, p.Issuer, p.Audience, p.Subject, string(claims), sc, p.Principal, nullable(by.Principal), p.CreatedAt.UnixNano()); err != nil {
			return err
		}
		return record(tx, workspaceID, by, AuditCIPolicyAdded, p.ID, map[string]string{
			"issuer": p.Issuer, "subject": p.Subject, "principal": p.Principal, "scope": p.Scope})
	})
	if err != nil {
		return nil, err
	}
	if len(p.Claims) == 0 {
		p.Claims = nil
	}
	return &p, nil
}

// Policies lists the workspace's trust policies, oldest first.
func (c *Control) Policies(workspaceID string) ([]CIPolicy, error) {
	return c.policies(`WHERE workspace_id = ?`, workspaceID)
}

// PoliciesForIssuer lists every workspace's policies trusting issuer,
// oldest first.
func (c *Control) PoliciesForIssuer(issuer string) ([]CIPolicy, error) {
	return c.policies(`WHERE issuer = ?`, issuer)
}

func (c *Control) policies(where string, args ...any) ([]CIPolicy, error) {
	rows, err := c.db.Query(`SELECT id, workspace_id, issuer, audience, subject, claims, scope, principal, coalesce(created_by, ''), created_at
		FROM ci_policies `+where+` ORDER BY created_at`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CIPolicy
	for rows.Next() {
		var p CIPolicy
		var claims string
		var sc model.Scope
		var at int64
		if err := rows.Scan(&p.ID, &p.Workspace, &p.Issuer, &p.Audience, &p.Subject, &claims, &sc, &p.Principal, &p.CreatedBy, &at); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(claims), &p.Claims); err != nil {
			return nil, err
		}
		if len(p.Claims) == 0 {
			p.Claims = nil
		}
		p.Scope, p.CreatedAt = sc.String(), time.Unix(0, at).UTC()
		out = append(out, p)
	}
	return out, rows.Err()
}

// DeletePolicy removes a trust policy and revokes the live tokens
// exchanged under it, as by.
func (c *Control) DeletePolicy(by By, workspaceID, id string) error {
	tx, err := c.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM ci_policies WHERE workspace_id = ? AND id = ?`, workspaceID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return model.NotFound("no CI policy %q", id).WithHint("GET /v1/ci/policies lists them")
	}
	res, err = tx.Exec(`UPDATE tokens SET revoked_at = ? WHERE workspace_id = ? AND policy = ? AND revoked_at IS NULL`,
		time.Now().UnixNano(), workspaceID, id)
	if err != nil {
		return err
	}
	revoked, _ := res.RowsAffected()
	if err := record(tx, workspaceID, by, AuditCIPolicyRemoved, id, map[string]string{"tokens_revoked": count(revoked)}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	c.clearCache()
	return nil
}

// MintCIToken mints a CI token under policy p for the job whose token's
// sub claim is subject, lasting CITokenTTL. The raw token is returned
// once. A policy deleted since it was matched mints nothing. Expired CI
// tokens are pruned here: they can never authenticate again.
func (c *Control) MintCIToken(p CIPolicy, subject string) (string, time.Time, error) {
	now := time.Now()
	sc, err := model.ParseScope(p.Scope)
	if err != nil {
		return "", time.Time{}, err
	}
	raw := randID(TokenPrefix, 32)
	h := hashToken(raw)
	exp := now.Add(CITokenTTL).UTC()
	err = c.inTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM tokens WHERE kind = ? AND expires_at <= ?`, TokenCI, now.UnixNano()); err != nil {
			return err
		}
		res, err := tx.Exec(`INSERT INTO tokens(hash, workspace_id, principal, scope, created_at, kind, expires_at, policy)
			SELECT ?, ?, ?, ?, ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM ci_policies WHERE id = ?)`,
			h, p.Workspace, p.Principal, sc, now.UnixNano(), TokenCI, exp.UnixNano(), p.ID, p.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return model.Errf(model.CodeUnauthorized, "the CI policy was deleted")
		}
		ti := &TokenInfo{ID: h[:12], Principal: p.Principal, Scope: sc.String()}
		return record(tx, p.Workspace, By{Principal: p.Principal, Via: "ci:" + p.ID}, AuditTokenMinted, ti.ID,
			mintedDetail(ti, TokenCI, map[string]string{"policy": p.ID, "subject": subject}))
	})
	if err != nil {
		return "", time.Time{}, err
	}
	return raw, exp, nil
}

// errCIToken refuses a CI token a browser sign-in, which would outlast it.
var errCIToken = model.Forbidden("a CI token can't sign in a browser").
	WithHint("it lasts one job; exchange a fresh CI identity token instead")

// errCIMint refuses a CI token minting or rotating, in any mode.
var errCIMint = model.Forbidden("a CI token can't create or rotate tokens").
	WithHint("it lasts one job; exchange a fresh CI identity token instead")

// isCIToken reports whether the token with this hash is a CI token.
func (c *Control) isCIToken(h string) (bool, error) {
	var kind string
	err := c.db.QueryRow(`SELECT coalesce(kind, '') FROM tokens WHERE hash = ?`, h).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return kind == TokenCI, err
}

// MatchGlob reports whether s matches pattern, where * matches any run of
// characters (including none) and everything else is literal.
func MatchGlob(pattern, s string) bool {
	// Iterative wildcard match with backtracking to the last star.
	p, i, star, mark := 0, 0, -1, 0
	for i < len(s) {
		switch {
		case p < len(pattern) && pattern[p] == '*':
			star, mark = p, i
			p++
		case p < len(pattern) && pattern[p] == s[i]:
			p++
			i++
		case star >= 0:
			p, mark = star+1, mark+1
			i = mark
		default:
			return false
		}
	}
	for p < len(pattern) && pattern[p] == '*' {
		p++
	}
	return p == len(pattern)
}
