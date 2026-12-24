package api_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/model"
)

const appRedirect = "https://app.example/callback"

// withMCP serves e with a stand-in /mcp that answers with the caller's
// principal, so the OAuth endpoints are mounted (and, with oidc, OIDC
// sign-in configured).
func (e *env) withMCP(oidc, insecure bool) *env {
	e.srv.Close()
	s := &api.Server{Svc: e.svc, InsecureTokenMinting: insecure, MCP: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, _ := api.ActorFrom(r.Context())
		w.Write([]byte(a.Name))
	})}
	if oidc {
		s.OIDC = &api.OIDCConfig{Issuer: "http://127.0.0.1:1", ClientID: "qt", ClientSecret: "s"}
	}
	e.srv = httptest.NewServer(s.Handler())
	return e
}

// register registers a client with these redirect URIs and returns its id.
func (e *env) register(t *testing.T, uris ...string) string {
	t.Helper()
	r := e.do("", "POST", "/v1/oauth/register", map[string]any{"client_name": "App", "redirect_uris": uris})
	if r.code != 201 {
		t.Fatalf("register: %d %s", r.code, r.raw)
	}
	return r.body["client_id"].(string)
}

// authz is an authorization request's query: S256 PKCE with a fresh
// verifier (returned), state "st", plus extra key/value pairs.
func authz(client, redirect string, extra ...string) (string, string) {
	v := oauth2.GenerateVerifier()
	q := url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {redirect}, "state": {"st"},
		"code_challenge": {oauth2.S256ChallengeFromVerifier(v)}, "code_challenge_method": {"S256"}}
	for i := 0; i+1 < len(extra); i += 2 {
		q.Set(extra[i], extra[i+1])
	}
	return q.Encode(), v
}

// decide posts the approve page's decision as the browser session sess.
func (e *env) decide(sess, query string, body map[string]any) resp {
	body["request"] = query
	return e.cookieDo(sess, "POST", "/v1/oauth/authorize", body, sameSite...)
}

// approved approves query as sess and returns the redirect's parameters.
func (e *env) approved(t *testing.T, sess, query string) url.Values {
	t.Helper()
	r := e.decide(sess, query, map[string]any{"approve": true})
	if r.code != 200 {
		t.Fatalf("approve: %d %s", r.code, r.raw)
	}
	return redirectParams(t, r.body["redirect"].(string))
}

func redirectParams(t *testing.T, s string) url.Values {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query()
}

// exchange is the client's token request.
func (e *env) exchange(client, code, redirect, verifier string, extra ...string) resp {
	f := url.Values{"grant_type": {"authorization_code"}, "client_id": {client}, "code": {code}, "redirect_uri": {redirect}, "code_verifier": {verifier}}
	for i := 0; i+1 < len(extra); i += 2 {
		f.Set(extra[i], extra[i+1])
	}
	return e.do("", "POST", "/v1/oauth/token", f.Encode(), "Content-Type", "application/x-www-form-urlencoded")
}

func TestOAuthMetadata(t *testing.T) {
	e := newEnv(t).withMCP(true, false)
	for _, p := range []string{"/.well-known/oauth-protected-resource/mcp", "/.well-known/oauth-protected-resource"} {
		r := e.do("", "GET", p, nil)
		if r.code != 200 || r.body["resource"] != e.srv.URL+"/mcp" || r.body["authorization_servers"].([]any)[0] != e.srv.URL || r.header.Get("Access-Control-Allow-Origin") != "*" {
			t.Fatalf("%s: %d %s", p, r.code, r.raw)
		}
	}
	// Behind a TLS proxy, every URL is the one the client reached.
	o := strings.Replace(e.srv.URL, "http://", "https://", 1)
	r := e.do("", "GET", "/.well-known/oauth-authorization-server", nil, "X-Forwarded-Proto", "https")
	if r.code != 200 || r.body["issuer"] != o || r.body["authorization_endpoint"] != o+"/oauth/authorize" ||
		r.body["token_endpoint"] != o+"/v1/oauth/token" || r.body["registration_endpoint"] != o+"/v1/oauth/register" ||
		!strings.Contains(r.raw, `"code_challenge_methods_supported":["S256"]`) || !strings.Contains(r.raw, `"token_endpoint_auth_methods_supported":["none"]`) ||
		r.body["authorization_response_iss_parameter_supported"] != true || strings.Contains(r.raw, "jwks_uri") {
		t.Fatalf("server metadata: %d %s", r.code, r.raw)
	}
	if r := e.do("", "OPTIONS", "/v1/oauth/token", nil); r.code != 204 || r.header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("preflight: %d %v", r.code, r.header)
	}
	if r := e.do("", "GET", "/v1/oauth/token", nil); r.code != 405 || r.body["error"] != "invalid_request" {
		t.Fatalf("GET token: %d %s", r.code, r.raw)
	}

	// /mcp's 401 says where to look; a bad token is invalid_token.
	want := `Bearer resource_metadata="` + e.srv.URL + `/.well-known/oauth-protected-resource/mcp"`
	if r := e.do("", "POST", "/mcp", "{}"); r.code != 401 || r.header.Get("WWW-Authenticate") != want {
		t.Fatalf("no token: %d %v", r.code, r.header)
	}
	if r := e.do("cutie_nope", "POST", "/mcp", "{}"); r.code != 401 || r.header.Get("WWW-Authenticate") != want+`, error="invalid_token"` {
		t.Fatalf("bad token: %d %v", r.code, r.header)
	}
	if r := e.do(e.agent, "POST", "/mcp", "{}"); r.code != 200 || r.raw != "agent-1" {
		t.Fatalf("bearer: %d %s", r.code, r.raw)
	}

	// Without /mcp there is nothing to authorize for.
	if r := newEnv(t).do("", "GET", "/.well-known/oauth-authorization-server", nil); r.code != 404 {
		t.Fatalf("metadata without /mcp: %d", r.code)
	}
	// Nor without someone able to approve (T-169): no OIDC sign-in and no
	// insecure token minting means no MCP OAuth at all.
	plain := newEnv(t).withMCP(false, false)
	if r := plain.do("", "GET", "/.well-known/oauth-authorization-server", nil); r.code != 404 {
		t.Fatalf("metadata without OIDC: %d", r.code)
	}
	if r := plain.do("", "POST", "/mcp", "{}"); r.code != 401 || r.header.Get("WWW-Authenticate") != "" {
		t.Fatalf("challenge without OIDC: %d %v", r.code, r.header)
	}
	if r := plain.do(plain.agent, "GET", "/v1/oauth/authorize?"+first(authz("cc_x", appRedirect)), nil); r.code != 404 {
		t.Fatalf("authorize without OIDC: %d %s", r.code, r.raw)
	}
	if r := newEnv(t).withMCP(false, true).do("", "GET", "/.well-known/oauth-authorization-server", nil); r.code != 200 {
		t.Fatalf("metadata with insecure minting: %d", r.code)
	}
}

func TestOAuthRegister(t *testing.T) {
	e := newEnv(t).withMCP(true, false)
	// Unknown metadata is ignored; the reply says what qt grants.
	r := e.do("", "POST", "/v1/oauth/register", `{"client_name":" Claude ","redirect_uris":["https://claude.ai/api/mcp/auth_callback","http://localhost/callback"],
		"token_endpoint_auth_method":"client_secret_post","grant_types":["authorization_code","refresh_token"],"logo_uri":"https://x","made_up":1}`)
	if r.code != 201 || !strings.HasPrefix(r.body["client_id"].(string), "cc_") || r.body["client_name"] != "Claude" ||
		r.body["token_endpoint_auth_method"] != "none" || !strings.Contains(r.raw, `"grant_types":["authorization_code"]`) ||
		r.body["client_secret"] != nil || r.body["client_id_issued_at"] == nil || r.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("register: %d %s", r.code, r.raw)
	}
	if r := e.do("", "POST", "/v1/oauth/register", `{"redirect_uris":["https://a.example/cb"]}`); r.body["client_name"] != "MCP client" {
		t.Fatalf("default name: %s", r.raw)
	}
	// The name is display text (model.CheckDisplayName), cut to 40 bytes on a
	// character boundary; anything else registers as the default.
	for in, want := range map[string]string{
		`"Claude\u0007"`:                     "MCP client",
		`"\u200d"`:                           "MCP client",
		`"👩\u200d💻 agent"`:                   "👩\u200d💻 agent",
		`"a` + strings.Repeat("é", 25) + `"`: "a" + strings.Repeat("é", 19), // byte 40 is mid-é
	} {
		r := e.do("", "POST", "/v1/oauth/register", `{"client_name":`+in+`,"redirect_uris":["https://a.example/cb"]}`)
		if r.code != 201 || r.body["client_name"] != want {
			t.Errorf("client_name %s: %d %s", in, r.code, r.raw)
		}
	}
	for body, code := range map[string]string{
		`{}`: "invalid_redirect_uri",
		`{"redirect_uris":["http://app.example/cb"]}`:  "invalid_redirect_uri",
		`{"redirect_uris":["https://a.example/cb#x"]}`: "invalid_redirect_uri",
		`{"redirect_uris":["javascript:alert(1)"]}`:    "invalid_redirect_uri",
		`{"redirect_uris":["/cb"]}`:                    "invalid_redirect_uri",
		// A look-alike host (Cyrillic а), raw or escaped, would read as claude.ai on the approve page.
		`{"redirect_uris":["https://claude.аi/cb"]}`:                                                              "invalid_redirect_uri",
		`{"redirect_uris":["https://claude.%D0%B0i/cb"]}`:                                                         "invalid_redirect_uri",
		`{"redirect_uris":["https://a/1","https://a/2","https://a/3","https://a/4","https://a/5","https://a/6"]}`: "invalid_redirect_uri",
		`not json`: "invalid_client_metadata",
	} {
		if r := e.do("", "POST", "/v1/oauth/register", body); r.code != 400 || r.body["error"] != code {
			t.Errorf("%s: %d %s", body, r.code, r.raw)
		}
	}
}

func TestOAuthAuthorizeRequest(t *testing.T) {
	e := newEnv(t).withMCP(true, false)
	app := e.register(t, appRedirect, "http://127.0.0.1/callback")
	sess := e.sso("agent-1", model.ScopeWrite)
	get := func(q string) resp { return e.cookieDo(sess, "GET", "/v1/oauth/authorize?"+q, nil) }

	q, _ := authz(app, appRedirect)
	if r := get(q); r.code != 200 || r.body["client"] != "App" || r.body["redirect_host"] != "app.example" || r.body["access"] != "write" || r.body["local"] != nil {
		t.Fatalf("describe: %d %s", r.code, r.raw)
	}
	// Unknown parameters are ignored, as RFC 6749 §3.1 requires (T-229:
	// every other route rejects them).
	if r := get(q + "&prompt=consent"); r.code != 200 || r.body["client"] != "App" {
		t.Fatalf("unknown authorization parameter: %d %s", r.code, r.raw)
	}
	// Loopback redirects match on any port (RFC 8252 §7.3), not on another path.
	if q, _ := authz(app, "http://127.0.0.1:5555/callback"); get(q).body["local"] != true {
		t.Fatalf("loopback with a port: %s", get(q).raw)
	}
	// What can't be trusted to redirect to is shown, not redirected.
	for name, q := range map[string]string{
		"unknown client":     first(authz("cc_nope", appRedirect)),
		"another redirect":   first(authz(app, "https://evil.example/callback")),
		"loopback, new path": first(authz(app, "http://127.0.0.1:5555/other")),
		"no redirect":        first(authz(app, "")),
	} {
		if r := get(q); r.code != 400 || r.errCode() != "invalid" || strings.Contains(r.raw, "redirect") && strings.Contains(r.raw, `"extra"`) {
			t.Errorf("%s: %d %s", name, r.code, r.raw)
		}
	}
	// Other errors go back to the client, with state and iss.
	for name, c := range map[string]struct{ q, err string }{
		"no PKCE":          {strings.Replace(first(authz(app, appRedirect)), "code_challenge_method=S256", "", 1), "invalid_request"},
		"plain PKCE":       {first(authz(app, appRedirect, "code_challenge_method", "plain")), "invalid_request"},
		"token response":   {first(authz(app, appRedirect, "response_type", "token")), "unsupported_response_type"},
		"another resource": {first(authz(app, appRedirect, "resource", "https://other.example/mcp")), "invalid_target"},
	} {
		r := get(c.q)
		ex, _ := r.body["error"].(map[string]any)["extra"].(map[string]any)
		red, _ := ex["redirect"].(string)
		p := redirectParams(t, red)
		if r.code != 400 || !strings.HasPrefix(red, appRedirect+"?") || p.Get("error") != c.err || p.Get("state") != "st" || p.Get("iss") != e.srv.URL {
			t.Errorf("%s: %d %s", name, r.code, r.raw)
		}
	}
	// The resource may differ in case and a trailing slash.
	if r := get(first(authz(app, appRedirect, "resource", strings.ToUpper(e.srv.URL)+"/mcp/"))); r.code != 200 {
		t.Fatalf("resource variant: %d %s", r.code, r.raw)
	}

	// Approving takes the browser session, from this site.
	q, _ = authz(app, appRedirect)
	if r := e.do(e.agent, "POST", "/v1/oauth/authorize", map[string]any{"request": q, "approve": true}); r.code != 403 {
		t.Fatalf("bearer approve: %d %s", r.code, r.raw)
	}
	if r := e.cookieDo(sess, "POST", "/v1/oauth/authorize", map[string]any{"request": q, "approve": true}, "Sec-Fetch-Site", "cross-site"); r.code != 403 {
		t.Fatalf("cross-site approve: %d %s", r.code, r.raw)
	}
	if r := e.decide(sess, q, map[string]any{"approve": true, "access": "admin"}); r.code != 403 {
		t.Fatalf("write session granting admin: %d %s", r.code, r.raw)
	}
	r := e.decide(sess, q, map[string]any{})
	if p := redirectParams(t, r.body["redirect"].(string)); r.code != 200 || p.Get("error") != "access_denied" || p.Get("state") != "st" || p.Get("code") != "" {
		t.Fatalf("deny: %d %s", r.code, r.raw)
	}
	p := e.approved(t, sess, q)
	if !strings.HasPrefix(p.Get("code"), "co_") || p.Get("state") != "st" || p.Get("iss") != e.srv.URL {
		t.Fatalf("approve: %v", p)
	}

	// Asking only for read makes read the default; a read person can't
	// give more.
	read := e.sso("viewer", model.ScopeRead)
	if r := e.cookieDo(read, "GET", "/v1/oauth/authorize?"+first(authz(app, appRedirect, "scope", "read write")), nil); r.body["access"] != "read" {
		t.Fatalf("read person's default: %s", r.raw)
	}
	if r := get(first(authz(app, appRedirect, "scope", "read"))); r.body["access"] != "read" {
		t.Fatalf("read asked for: %s", r.raw)
	}
	if r := get(first(authz(app, appRedirect, "scope", "read offline_access"))); r.body["access"] != "read" {
		t.Fatalf("read with an unknown scope: %s", r.raw)
	}
}

func first(a, _ string) string { return a }

// Without OIDC, a server that allows insecure token minting offers MCP
// OAuth to a browser signed in with a token (T-169).
func TestOAuthTokenWithoutOIDC(t *testing.T) {
	e := newEnv(t).withMCP(false, true)
	app := e.register(t, appRedirect)
	// Ann signs in to the browser with a token: no OIDC on this server.
	ann, annInfo, _ := e.svc.Ctl.MintToken(control.ServerAdmin, e.ws, "ann", model.ScopeWrite, "", "")
	sess := e.signIn(t, ann)
	code := func() (string, string) {
		q, v := authz(app, appRedirect)
		return e.approved(t, sess, q).Get("code"), v
	}

	c, v := code()
	for name, r := range map[string]resp{
		"wrong grant":   e.do("", "POST", "/v1/oauth/token", "grant_type=password&client_id="+app, "Content-Type", "application/x-www-form-urlencoded"),
		"JSON body":     e.do("", "POST", "/v1/oauth/token", map[string]any{"grant_type": "authorization_code"}, "Content-Type", "application/json"),
		"no verifier":   e.exchange(app, c, appRedirect, ""),
		"unknown":       e.exchange("cc_nope", c, appRedirect, v),
		"bad resource":  e.exchange(app, c, appRedirect, v, "resource", "https://other.example/mcp"),
		"repeated code": e.do("", "POST", "/v1/oauth/token", "grant_type=authorization_code&code=a&code=b", "Content-Type", "application/x-www-form-urlencoded"),
	} {
		want := map[string]string{"wrong grant": "unsupported_grant_type", "unknown": "invalid_client", "bad resource": "invalid_target"}[name]
		if want == "" {
			want = "invalid_request"
		}
		if r.body["error"] != want || r.code != map[bool]int{true: 401, false: 400}[want == "invalid_client"] {
			t.Errorf("%s: %d %s", name, r.code, r.raw)
		}
	}
	if r := e.exchange(app, c, appRedirect, v+"x"); r.code != 400 || r.body["error"] != "invalid_grant" {
		t.Fatalf("wrong verifier: %d %s", r.code, r.raw)
	}
	if r := e.exchange(app, c, appRedirect, v); r.body["error"] != "invalid_grant" {
		t.Fatalf("a code survives a wrong verifier: %d %s", r.code, r.raw)
	}

	// The exchange: an owned token for ann, named for the client.
	c, v = code()
	r := e.exchange(app, c, appRedirect, v, "resource", e.srv.URL+"/mcp")
	tok, _ := r.body["access_token"].(string)
	if r.code != 200 || !strings.HasPrefix(tok, "cutie_") || r.body["token_type"] != "Bearer" || r.body["scope"] != "write" ||
		r.body["refresh_token"] != nil || r.body["expires_in"] != nil || r.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("token: %d %s", r.code, r.raw)
	}
	if m := e.do(tok, "POST", "/mcp", "{}"); m.code != 200 || m.raw != "ann" {
		t.Fatalf("/mcp with the token: %d %s", m.code, m.raw)
	}
	if l := e.do(ann, "GET", "/v1/tokens", nil); !strings.Contains(l.raw, `"name":"App (app.example)"`) || !strings.Contains(l.raw, `"expires_at"`) {
		t.Fatalf("listed: %s", l.raw)
	}
	// A replayed code revokes the token it gave.
	if r := e.exchange(app, c, appRedirect, v); r.body["error"] != "invalid_grant" {
		t.Fatalf("replay: %d %s", r.code, r.raw)
	}
	if m := e.do(tok, "POST", "/mcp", "{}"); m.code != 401 {
		t.Fatalf("token of a replayed code: %d", m.code)
	}

	// Revoking the token ann signed in with leaves the client connected:
	// tokens have no lineage, which is what insecure minting accepts.
	c, v = code()
	tok = e.exchange(app, c, appRedirect, v).body["access_token"].(string)
	if err := e.svc.Ctl.RevokeToken(control.ServerAdmin, e.ws, annInfo.ID); err != nil {
		t.Fatal(err)
	}
	if m := e.do(tok, "POST", "/mcp", "{}"); m.code != 200 {
		t.Fatalf("after revoking the sign-in token: %d %v", m.code, m.header)
	}

	// An expired code.
	old := control.OAuthCodeTTL
	control.OAuthCodeTTL = -time.Second // expired at birth, whatever the clock's resolution (Windows: ~16 ms)
	t.Cleanup(func() { control.OAuthCodeTTL = old })
	sess = e.signIn(t, e.agent)
	q, v := authz(app, appRedirect)
	if r := e.exchange(app, e.approved(t, sess, q).Get("code"), appRedirect, v); r.body["error"] != "invalid_grant" {
		t.Fatalf("expired code: %d %s", r.code, r.raw)
	}
}

func TestOAuthWithOIDC(t *testing.T) {
	e := newEnv(t).withMCP(true, false)
	app := e.register(t, appRedirect)
	ctl := e.svc.Ctl
	id, err := ctl.CreateIdentity(control.ServerAdmin, e.ws, "ann@example.com", "ann", model.ScopeAdmin)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := ctl.SessionFromIdentity(id.ID)
	if err != nil {
		t.Fatal(err)
	}
	q, v := authz(app, appRedirect)
	if r := e.cookieDo(sess, "GET", "/v1/oauth/authorize?"+q, nil); r.body["access"] != "write" {
		t.Fatalf("an admin's default is write: %s", r.raw)
	}
	r := e.decide(sess, q, map[string]any{"approve": true, "access": "admin"})
	if r.code != 200 {
		t.Fatalf("admin opt-in: %d %s", r.code, r.raw)
	}
	tr := e.exchange(app, redirectParams(t, r.body["redirect"].(string)).Get("code"), appRedirect, v)
	tok, _ := tr.body["access_token"].(string)
	if tr.body["scope"] != "admin" {
		t.Fatalf("token: %s", tr.raw)
	}
	// Removing the person revokes it: they own it.
	if _, err := ctl.RemoveMember(control.ServerAdmin, e.ws, id.Principal); err != nil {
		t.Fatal(err)
	}
	if m := e.do(tok, "POST", "/mcp", "{}"); m.code != 401 {
		t.Fatalf("token of a removed person: %d", m.code)
	}
}
