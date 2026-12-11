package api_test

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc/oidctest"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/model"
)

const (
	ciAud     = "https://qt.test"
	ciSubject = "project_path:acme/app:ref_type:branch:ref:main"
)

// jobToken is a CI job's ID token from the test issuer (GitLab-shaped
// claims), with fields overridden or (nil) dropped.
func (is *testIssuer) jobToken(over map[string]any) string {
	return is.signWith(is.key, over)
}

func (is *testIssuer) signWith(key *rsa.PrivateKey, over map[string]any) string {
	c := map[string]any{
		"iss": is.srv.URL, "aud": ciAud, "sub": ciSubject,
		"iat": time.Now().Unix(), "exp": time.Now().Add(5 * time.Minute).Unix(),
		"project_path": "acme/app", "ref": "main", "ref_protected": "true",
	}
	for k, v := range over {
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
	}
	b, _ := json.Marshal(c)
	return oidctest.SignIDToken(key, "k1", "RS256", string(b))
}

// ciEnv is a test env whose server allows the test issuer (and a second,
// policy-less one) as CI issuers.
func ciEnv(t *testing.T) (*env, *testIssuer, *testIssuer) {
	e := newEnv(t)
	is, other := newTestIssuer(t), newTestIssuer(t)
	e.srv.Close()
	e.srv = httptest.NewServer((&api.Server{Svc: e.svc, CIIssuers: []string{is.srv.URL, other.srv.URL}}).Handler())
	return e, is, other
}

func (e *env) addPolicy(tok string, p map[string]any) resp {
	e.t.Helper()
	body := map[string]any{"issuer": "", "audience": ciAud, "subject": ciSubject, "scope": "write", "principal": "gitlab-ci"}
	for k, v := range p {
		body[k] = v
	}
	return e.do(tok, "POST", "/v1/ci/policies", body)
}

func (e *env) ciExchange(jwt string, ws ...string) resp {
	e.t.Helper()
	body := map[string]any{"jwt": jwt}
	if len(ws) > 0 {
		body["workspace"] = ws[0]
	}
	return e.do("", "POST", "/v1/auth/ci/token", body)
}

func TestCITokenExchange(t *testing.T) {
	e, is, other := ciEnv(t)

	// Policies: admin only, read or write, a real subject, an allowed issuer.
	for _, c := range []struct {
		name string
		p    map[string]any
	}{
		{"admin scope", map[string]any{"scope": "admin"}},
		{"match-all subject", map[string]any{"subject": "**"}},
		{"wildcard namespace", map[string]any{"subject": "project_path:*:ref_type:branch:ref:main"}},
		{"reserved principal", map[string]any{"principal": "system"}},
		{"issuer not allowed", map[string]any{"issuer": "https://ci.example.invalid"}},
		{"claim with its own field", map[string]any{"claims": map[string]string{"aud": "x"}}},
	} {
		c.p["issuer"] = cmpOr(c.p["issuer"], is.srv.URL)
		if r := e.addPolicy(e.admin, c.p); r.code != 400 {
			t.Errorf("%s: %d %s", c.name, r.code, r.raw)
		}
	}
	if r := e.do(e.read, "GET", "/v1/people", nil); strings.Contains(r.raw, "gitlab-ci") {
		t.Fatalf("a refused policy added its principal: %s", r.raw)
	}
	r := e.addPolicy(e.admin, map[string]any{"issuer": is.srv.URL, "claims": map[string]string{"ref_protected": "true"}})
	if r.code != 201 || r.body["principal"] != "gitlab-ci" || r.body["created_by"] != "root" {
		t.Fatalf("create policy: %d %s", r.code, r.raw)
	}
	policyID := r.body["id"].(string)
	if r := e.do(e.read, "GET", "/v1/people", nil); !strings.Contains(r.raw, "gitlab-ci") {
		t.Fatalf("the policy's principal isn't a member: %s", r.raw)
	}
	if r := e.do(e.admin, "GET", "/v1/ci/policies", nil); r.code != 200 || !strings.Contains(r.raw, policyID) {
		t.Fatalf("list: %d %s", r.code, r.raw)
	}

	// A matching job gets a write token; its writes name the CI principal.
	r = e.ciExchange(is.jobToken(nil))
	if r.code != 201 || r.body["principal"] != "gitlab-ci" || r.body["scope"] != "write" {
		t.Fatalf("exchange: %d %s", r.code, r.raw)
	}
	ci := r.body["token"].(string)
	if exp, _ := time.Parse(time.RFC3339Nano, r.body["expires_at"].(string)); time.Until(exp) > control.CITokenTTL || time.Until(exp) < control.CITokenTTL-time.Minute {
		t.Fatalf("expires_at %v", exp)
	}
	w := e.do(ci, "POST", "/v1/tickets", map[string]any{"title": "from CI"})
	if w.code != 201 {
		t.Fatalf("write with the CI token: %d %s", w.code, w.raw)
	}
	if g := e.do(e.read, "GET", "/v1/tickets/T-1?fields=%2Breporter", nil); g.body["reporter"] != "gitlab-ci" {
		t.Fatalf("reporter: %s", g.raw)
	}

	// It can't turn itself into a lasting credential, even where the server
	// allows tokens to mint (T-169), and isn't listed.
	if r := e.do(ci, "POST", "/v1/tokens", map[string]any{"scope": "read"}); r.code != 403 {
		t.Fatalf("CI token minted a token: %d %s", r.code, r.raw)
	}
	if r := e.insecureDo(ci, "POST", "/v1/tokens", map[string]any{"scope": "read"}); r.code != 403 || !strings.Contains(r.raw, "CI token") {
		t.Fatalf("CI token minted a token with insecure minting: %d %s", r.code, r.raw)
	}
	if r := e.do("", "POST", "/v1/session", map[string]any{"token": ci}, "Sec-Fetch-Site", "same-origin"); r.code != 403 {
		t.Fatalf("CI token opened a session: %d %s", r.code, r.raw)
	}
	if r := e.do(e.admin, "GET", "/v1/tokens?all=true", nil); strings.Contains(r.raw, "gitlab-ci") {
		t.Fatalf("CI token listed: %s", r.raw)
	}

	// Refusals: 401 with a hint naming what didn't match, never the policy.
	wrongKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	for _, c := range []struct{ name, jwt, want string }{
		{"another project", is.jobToken(map[string]any{"sub": "project_path:evil/app:ref_type:branch:ref:main"}), "no policy matches subject"},
		{"another branch", is.jobToken(map[string]any{"sub": "project_path:acme/app:ref_type:branch:ref:feature"}), "no policy matches subject"},
		{"unprotected ref", is.jobToken(map[string]any{"ref_protected": "false"}), "claim ref_protected"},
		{"expired", is.jobToken(map[string]any{"exp": time.Now().Add(-time.Minute).Unix()}), "expired"},
		{"wrong audience", is.jobToken(map[string]any{"aud": "https://elsewhere.test"}), "audience https://elsewhere.test"},
		{"tampered signature", is.signWith(wrongKey, nil), "signature"},
		{"allowed issuer, no policy", other.jobToken(map[string]any{"iss": other.srv.URL}), "no workspace trusts issuer"},
		{"issuer not allowed", is.jobToken(map[string]any{"iss": "https://ci.example.invalid"}), "isn't allowed"},
		{"not a JWT", "nope", "not a JWT"},
	} {
		r := e.ciExchange(c.jwt)
		if r.code != 401 || r.errCode() != model.CodeUnauthorized || !strings.Contains(r.raw, c.want) {
			t.Errorf("%s: %d %s, want 401 with %q", c.name, r.code, r.raw, c.want)
		}
		if strings.Contains(r.raw, "gitlab-ci") {
			t.Errorf("%s: the refusal leaks the policy: %s", c.name, r.raw)
		}
	}

	// Deleting the policy revokes its tokens at once.
	if r := e.do(e.admin, "DELETE", "/v1/ci/policies/"+policyID, nil); r.code != 204 {
		t.Fatalf("delete: %d %s", r.code, r.raw)
	}
	if r := e.do(ci, "GET", "/v1/me", nil); r.code != 401 {
		t.Fatalf("token of a deleted policy: %d %s", r.code, r.raw)
	}
	if r := e.ciExchange(is.jobToken(nil)); r.code != 401 {
		t.Fatalf("exchange after delete: %d %s", r.code, r.raw)
	}
}

func cmpOr(v any, def string) any {
	if v == nil {
		return def
	}
	return v
}

// A CI token stops at its expiry, even while its authentication is cached.
func TestCITokenExpires(t *testing.T) {
	e, is, _ := ciEnv(t)
	old := control.CITokenTTL
	control.CITokenTTL = 1500 * time.Millisecond
	t.Cleanup(func() { control.CITokenTTL = old })
	if r := e.addPolicy(e.admin, map[string]any{"issuer": is.srv.URL, "scope": "read"}); r.code != 201 {
		t.Fatal(r.raw)
	}
	r := e.ciExchange(is.jobToken(nil))
	if r.code != 201 || r.body["scope"] != "read" {
		t.Fatalf("exchange: %d %s", r.code, r.raw)
	}
	ci := r.body["token"].(string)
	if r := e.do(ci, "GET", "/v1/me", nil); r.code != 200 {
		t.Fatalf("fresh: %d %s", r.code, r.raw)
	}
	if r := e.do(ci, "POST", "/v1/tickets", map[string]any{"title": "x"}); r.code != 403 {
		t.Fatalf("read policy wrote: %d %s", r.code, r.raw)
	}
	time.Sleep(1600 * time.Millisecond)
	if r := e.do(ci, "GET", "/v1/me", nil); r.code != 401 {
		t.Fatalf("expired: %d %s", r.code, r.raw)
	}
}

// Removing the CI principal as a member removes its policies and tokens.
func TestCIPrincipalRemoved(t *testing.T) {
	e, is, _ := ciEnv(t)
	if r := e.addPolicy(e.admin, map[string]any{"issuer": is.srv.URL}); r.code != 201 {
		t.Fatal(r.raw)
	}
	ci := e.ciExchange(is.jobToken(nil)).body["token"].(string)
	if r := e.do(e.admin, "DELETE", "/v1/members/gitlab-ci", nil); r.code != 200 {
		t.Fatalf("remove: %d %s", r.code, r.raw)
	}
	if r := e.do(ci, "GET", "/v1/me", nil); r.code != 401 {
		t.Fatalf("token after removal: %d %s", r.code, r.raw)
	}
	if r := e.do(e.admin, "GET", "/v1/ci/policies", nil); strings.Contains(r.raw, "gitlab-ci") {
		t.Fatalf("policy after removal: %s", r.raw)
	}
}

// Matches in several workspaces need the request to name one; among one
// workspace's matches the highest scope wins.
func TestCIWorkspaceChoice(t *testing.T) {
	e, is, _ := ciEnv(t)
	if r := e.addPolicy(e.admin, map[string]any{"issuer": is.srv.URL, "scope": "read", "principal": "ci-read"}); r.code != 201 {
		t.Fatal(r.raw)
	}
	if r := e.addPolicy(e.admin, map[string]any{"issuer": is.srv.URL, "subject": "project_path:acme/*"}); r.code != 201 {
		t.Fatal(r.raw)
	}
	if r := e.ciExchange(is.jobToken(nil)); r.code != 201 || r.body["scope"] != "write" || r.body["principal"] != "gitlab-ci" {
		t.Fatalf("best match: %d %s", r.code, r.raw)
	}
	w2, err := e.svc.Ctl.CreateWorkspace("beta")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Ctl.CreatePolicy(control.ServerAdmin, w2.ID, control.CIPolicy{Issuer: is.srv.URL, Audience: ciAud, Subject: ciSubject, Scope: "read", Principal: "beta-ci"}); err != nil {
		t.Fatal(err)
	}
	if r := e.ciExchange(is.jobToken(nil)); r.code != 400 || !strings.Contains(r.raw, "CUTIE_WORKSPACE") {
		t.Fatalf("ambiguous: %d %s", r.code, r.raw)
	}
	if r := e.ciExchange(is.jobToken(nil), "beta"); r.code != 201 || r.body["principal"] != "beta-ci" {
		t.Fatalf("named workspace: %d %s", r.code, r.raw)
	}
	// A workspace that doesn't exist is refused like one with no policy:
	// the public endpoint doesn't reveal which names exist.
	if _, err := e.svc.Ctl.CreateWorkspace("gamma"); err != nil {
		t.Fatal(err)
	}
	none, missing := e.ciExchange(is.jobToken(nil), "gamma"), e.ciExchange(is.jobToken(nil), "nope")
	if none.code != 401 || strings.ReplaceAll(none.raw, "gamma", "X") != strings.ReplaceAll(missing.raw, "nope", "X") {
		t.Fatalf("policy-less %d %s, missing %d %s", none.code, none.raw, missing.code, missing.raw)
	}
}

func TestCLIDownload(t *testing.T) {
	e := newEnv(t)
	if r := e.do("", "GET", "/v1/cli?os=plan9&arch=mips", nil); r.code != 404 || !strings.Contains(r.raw, "this server runs") {
		t.Fatalf("other platform: %d %s", r.code, r.raw)
	}
	r := e.do("", "GET", "/v1/cli", nil)
	if r.code != 200 || r.header.Get("Content-Type") != "application/octet-stream" || len(r.raw) < 1<<20 {
		t.Fatalf("download: %d %s, %d bytes", r.code, r.header, len(r.raw))
	}
}
