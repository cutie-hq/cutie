package api

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/model"
)

// CI trust (T-133): a CI job's OIDC token, from an issuer the operator
// allows and matching a workspace's trust policy, is exchanged for a
// short-lived qt token (control.MintCIToken).

// DefaultCIIssuers are the hosted CI providers every server trusts as
// policy issuers; qt serve --ci-issuer adds self-hosted ones.
var DefaultCIIssuers = []string{"https://gitlab.com", "https://token.actions.githubusercontent.com"}

// ciIssuers is the operator's issuer allowlist and one lazily discovered
// provider per issuer. Only an allowed issuer that a policy names is ever
// fetched, so an unauthenticated caller can't aim the server's requests
// anywhere; a failed discovery isn't cached. go-oidc's key set caches the
// issuer's keys and refetches on an unknown key id (rotation).
type ciIssuers struct {
	allowed []string

	mu        sync.Mutex
	providers map[string]*oidc.Provider
}

func newCIIssuers(extra []string) *ciIssuers {
	al := slices.Clone(DefaultCIIssuers)
	for _, e := range extra {
		if e = strings.TrimSpace(e); e != "" && !slices.Contains(al, e) {
			al = append(al, e)
		}
	}
	return &ciIssuers{allowed: al, providers: map[string]*oidc.Provider{}}
}

func (c *ciIssuers) allows(iss string) bool { return slices.Contains(c.allowed, iss) }

// provider discovers outside the lock, so an unreachable issuer stalls
// only its own exchanges, not every other issuer's.
func (c *ciIssuers) provider(ctx context.Context, iss string) (*oidc.Provider, error) {
	c.mu.Lock()
	p := c.providers[iss]
	c.mu.Unlock()
	if p != nil {
		return p, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	p, err := oidc.NewProvider(ctx, iss)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if prev := c.providers[iss]; prev != nil {
		return prev, nil
	}
	c.providers[iss] = p
	return p, nil
}

func (s *Server) ciTrust() *ciIssuers {
	s.ciOnce.Do(func() { s.ci = newCIIssuers(s.CIIssuers) })
	return s.ci
}

// --- policies (admin) -------------------------------------------------------

type ciPolicyReq struct {
	Issuer   string            `json:"issuer" jsonschema:"the CI provider's OIDC issuer, e.g. https://gitlab.com or https://token.actions.githubusercontent.com; self-hosted ones must be allowed by the server's operator (qt serve --ci-issuer)"`
	Audience string            `json:"audience" jsonschema:"the aud the job's token must carry; use this server's URL"`
	Subject  string            `json:"subject" jsonschema:"glob over the token's sub claim (* matches any run of characters), e.g. project_path:group/repo:ref_type:branch:ref:main or repo:owner/repo:ref:refs/heads/main; the namespace (group or owner) must be literal and end at a /, e.g. project_path:mygroup/*:... or repo:myorg/*:..., unless a literal namespace_path, project_path, repository_owner or repository claim pins it"`
	Claims   map[string]string `json:"claims,omitempty" jsonschema:"further string claims the token must match, each a glob"`
	Scope    string            `json:"scope" enum:"read,write"`
	// Principal joins the workspace as a member when the policy is created.
	Principal string `json:"principal" jsonschema:"who the CI job acts as (a non-person principal such as gitlab-ci): 1-64 of a-z 0-9 - _ ., not me, - or system"`
}

type ciPoliciesResp struct {
	Policies []control.CIPolicy `json:"policies"`
}

func (s *Server) listCIPolicies(w http.ResponseWriter, r *http.Request) error {
	ctl, err := s.ctl()
	if err != nil {
		return err
	}
	ps, err := ctl.Policies(actor(r).Workspace)
	if err != nil {
		return err
	}
	if ps == nil {
		ps = []control.CIPolicy{}
	}
	writeJSON(w, 200, ciPoliciesResp{Policies: ps})
	return nil
}

func (s *Server) createCIPolicy(w http.ResponseWriter, r *http.Request) error {
	var in ciPolicyReq
	if err := decode(r, &in); err != nil {
		return err
	}
	ctl, err := s.ctl()
	if err != nil {
		return err
	}
	p := control.CIPolicy{Issuer: in.Issuer, Audience: in.Audience, Subject: in.Subject, Claims: in.Claims, Scope: in.Scope, Principal: in.Principal}
	// Every check runs before the principal joins, so a refused policy
	// adds nobody.
	if _, err := control.CheckPolicy(&p); err != nil {
		return err
	}
	if !s.ciTrust().allows(p.Issuer) {
		return model.Invalid("issuer %s isn't allowed on this server", p.Issuer).
			WithHint("allowed: " + strings.Join(s.ciTrust().allowed, ", ") + "; the operator adds a self-hosted one with qt serve --ci-issuer")
	}
	a := actor(r)
	out, err := ctl.CreatePolicy(control.ByCredential(a.Name, credential(r)), a.Workspace, p)
	if err != nil {
		return err
	}
	// The principal joins once the policy exists, as for a minted token,
	// so a revoke sweeping its last other credential meanwhile can't
	// leave it removed with this policy live.
	if err := s.Svc.join(r.Context(), a, p.Principal, true); err != nil {
		return err
	}
	writeJSON(w, 201, out)
	return nil
}

func (s *Server) deleteCIPolicy(w http.ResponseWriter, r *http.Request) error {
	if err := decode(r, &struct{}{}); err != nil {
		return err
	}
	ctl, err := s.ctl()
	if err != nil {
		return err
	}
	// Its live CI tokens go with it; a principal left with no credential
	// leaves the workspace.
	a := actor(r)
	by := control.ByCredential(a.Name, credential(r))
	if err := s.Svc.RevokeSweep(r.Context(), a, func() error { return ctl.DeletePolicy(by, a.Workspace, r.PathValue("id")) }); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// --- the exchange (public) --------------------------------------------------

type ciTokenReq struct {
	JWT string `json:"jwt" jsonschema:"the CI job's OIDC token (GitLab id_tokens, GitHub Actions' ID token)"`
	// Workspace is needed only when policies in several workspaces trust
	// the token.
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace name or id; needed only when the token matches policies in several workspaces"`
}

type ciTokenResp struct {
	Token     string    `json:"token" jsonschema:"a cutie token for this job; it can't be refreshed, mint tokens or sign in a browser"`
	Principal string    `json:"principal"`
	Scope     string    `json:"scope" enum:"read,write"`
	ExpiresAt time.Time `json:"expires_at"`
}

// ciUnauth is a refused exchange: 401, with a hint naming what didn't
// match and never a policy's contents.
func ciUnauth(msg, hint string, args ...any) *model.Error {
	return model.Errf(model.CodeUnauthorized, "CI token refused: "+msg, args...).WithHint(hint)
}

// unverifiedIssuer reads a JWT's iss claim without checking anything, to
// pick the provider that will verify it.
func unverifiedIssuer(raw string) (string, bool) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return "", false
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return "", false
	}
	var c struct {
		Iss string `json:"iss"`
	}
	if json.Unmarshal(b, &c) != nil || c.Iss == "" {
		return "", false
	}
	return c.Iss, true
}

func (s *Server) ciToken(w http.ResponseWriter, r *http.Request) error {
	var in ciTokenReq
	if err := decode(r, &in); err != nil {
		return err
	}
	ctl, err := s.ctl()
	if err != nil {
		return err
	}
	iss, ok := unverifiedIssuer(strings.TrimSpace(in.JWT))
	if !ok {
		return ciUnauth("not a JWT", "send the job's OIDC token: GitLab id_tokens, or GitHub Actions' ID token (permissions: id-token: write)")
	}
	if !s.ciTrust().allows(iss) {
		return ciUnauth("issuer %s isn't allowed on this server", "the server's operator allows a self-hosted issuer with qt serve --ci-issuer", iss)
	}
	ps, err := ctl.PoliciesForIssuer(iss)
	if err != nil {
		return err
	}
	if in.Workspace != "" {
		// A workspace that doesn't exist is refused like one with no
		// policy, so this public endpoint doesn't reveal which names exist.
		keep := ""
		ws, err := ctl.Workspace(in.Workspace)
		var me *model.Error
		switch {
		case err == nil:
			keep = ws.ID
		case !errors.As(err, &me) || me.Code != model.CodeNotFound:
			return err
		}
		ps = slices.DeleteFunc(ps, func(p control.CIPolicy) bool { return p.Workspace != keep })
		if len(ps) == 0 {
			return ciUnauth("no workspace %q trusts issuer %s", "check CUTIE_WORKSPACE", in.Workspace, iss)
		}
	}
	if len(ps) == 0 {
		return ciUnauth("no workspace trusts issuer %s", "a workspace admin registers a policy: qt ci policy add (POST /v1/ci/policies)", iss)
	}
	prov, err := s.ciTrust().provider(r.Context(), iss)
	if err != nil {
		return model.Errf(model.CodeUnavailable, "can't reach issuer %s to verify the token", iss).WithHint("retry shortly")
	}
	tok, err := prov.VerifierContext(r.Context(), &oidc.Config{SkipClientIDCheck: true}).Verify(r.Context(), in.JWT)
	if err != nil {
		var exp *oidc.TokenExpiredError
		if errors.As(err, &exp) {
			return ciUnauth("the token expired at %s", "use the current job's token", exp.Expiry.UTC().Format(time.RFC3339))
		}
		return ciUnauth("the token's signature or format is invalid", "send the job's token unmodified")
	}
	var claims map[string]any
	if err := tok.Claims(&claims); err != nil {
		return ciUnauth("unreadable claims", "send the job's token unmodified")
	}
	p, err := matchPolicy(ps, tok, claims)
	if err != nil {
		return err
	}
	raw, exp, err := ctl.MintCIToken(*p, tok.Subject)
	if err != nil {
		return err
	}
	if s.Log != nil {
		// The job's sub is recorded nowhere else: events name the principal.
		s.Log.Info("ci token issued", "workspace", p.Workspace, "policy", p.ID, "principal", p.Principal,
			"scope", p.Scope, "issuer", iss, "subject", tok.Subject)
	}
	writeJSON(w, 201, ciTokenResp{Token: raw, Principal: p.Principal, Scope: p.Scope, ExpiresAt: exp})
	return nil
}

// matchPolicy picks the policy a verified token gets its qt token from:
// among those it matches, the highest scope, then the oldest. Matches in
// several workspaces need the request to name one. A miss names the
// furthest check that failed, in the token's own terms.
func matchPolicy(ps []control.CIPolicy, tok *oidc.IDToken, claims map[string]any) (*control.CIPolicy, error) {
	audOK, subOK := false, false
	failedClaim := ""
	var best *control.CIPolicy
	spaces := map[string]bool{}
	for i := range ps {
		p := &ps[i]
		if !slices.Contains(tok.Audience, p.Audience) {
			continue
		}
		audOK = true
		if !control.MatchGlob(p.Subject, tok.Subject) {
			continue
		}
		subOK = true
		if k := unmatchedClaim(p.Claims, claims); k != "" {
			failedClaim = k
			continue
		}
		spaces[p.Workspace] = true
		if best == nil || scopeOf(p) > scopeOf(best) {
			best = p
		}
	}
	switch {
	case !audOK:
		return nil, ciUnauth("no policy for issuer %s trusts audience %s", "set the token's aud to this server's URL (GitLab id_tokens aud; GitHub's audience request parameter, CUTIE_AUDIENCE)",
			tok.Issuer, strings.Join(tok.Audience, ", "))
	case !subOK:
		return nil, ciUnauth("no policy matches subject %q", "the job's project or branch isn't trusted; an admin lists policies with qt ci policy ls", tok.Subject)
	case best == nil:
		return nil, ciUnauth("subject %q matched, but claim %s didn't", "an admin lists policies with qt ci policy ls", tok.Subject, failedClaim)
	case len(spaces) > 1:
		return nil, model.Invalid("the token is trusted by %d workspaces", len(spaces)).WithHint("name one: workspace in the body (CUTIE_WORKSPACE for qt)")
	}
	return best, nil
}

func scopeOf(p *control.CIPolicy) model.Scope {
	sc, _ := model.ParseScope(p.Scope)
	return sc
}

// unmatchedClaim is the first required claim (sorted) the token doesn't
// match, or "". Strings match as they are; booleans and numbers by their
// JSON text.
func unmatchedClaim(want map[string]string, claims map[string]any) string {
	keys := make([]string, 0, len(want))
	for k := range want {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		var got string
		switch v := claims[k].(type) {
		case string:
			got = v
		case bool:
			got = strconv.FormatBool(v)
		case float64:
			got = strconv.FormatFloat(v, 'f', -1, 64)
		default:
			return k
		}
		if !control.MatchGlob(want[k], got) {
			return k
		}
	}
	return ""
}

// --- the CLI binary (public) ------------------------------------------------

type cliQuery struct {
	OS   string `query:"os" jsonschema:"the platform the binary must run on (GOOS, e.g. linux); refused when it isn't the server's"`
	Arch string `query:"arch" jsonschema:"GOARCH, e.g. amd64; refused when it isn't the server's"`
}

// cliBinary serves the running qt binary, so CI (the GitHub Action, the
// GitLab component) installs a client matching this server with nothing
// published elsewhere. Only the server's own platform exists here.
func (s *Server) cliBinary(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	osName, arch := cmp.Or(q.Get("os"), runtime.GOOS), cmp.Or(q.Get("arch"), runtime.GOARCH)
	if osName != runtime.GOOS || arch != runtime.GOARCH {
		return model.NotFound("no qt binary for %s/%s here: this server runs %s/%s", osName, arch, runtime.GOOS, runtime.GOARCH).
			WithHint("use a runner on " + runtime.GOOS + "/" + runtime.GOARCH + ", or build qt from source")
	}
	path, err := os.Executable()
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="qt"`)
	if s.Version != "" {
		w.Header().Set("X-Cutie-Version", s.Version)
	}
	http.ServeContent(w, r, "qt", st.ModTime(), f)
	return nil
}
