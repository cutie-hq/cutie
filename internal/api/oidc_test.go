package api_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc/oidctest"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/control"
)

const (
	testClientID     = "cutie-test"
	testClientSecret = "s3cret"
)

// testIssuer is a minimal OpenID provider: discovery and keys from
// go-oidc's oidctest, plus an authorize endpoint that approves at once as
// the configured user and a token endpoint that checks the client secret
// and PKCE before returning a signed ID token.
type testIssuer struct {
	t   *testing.T
	srv *httptest.Server
	key *rsa.PrivateKey

	mu sync.Mutex
	// The user the next authorization signs in as.
	sub, email string
	verified   bool
	// name is the ID token's name claim; empty sends none.
	name string
	// extra overrides ID token claims; a nil value drops the claim.
	extra map[string]any
	// badNonce makes the ID token carry the wrong nonce.
	badNonce bool
	// down makes every endpoint answer 503.
	down  bool
	codes map[string]grant
}

type grant struct{ nonce, challenge, redirect string }

func newTestIssuer(t *testing.T) *testIssuer {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	is := &testIssuer{t: t, key: key, codes: map[string]grant{}, verified: true}
	disc := &oidctest.Server{PublicKeys: []oidctest.PublicKey{{PublicKey: key.Public(), KeyID: "k1", Algorithm: "RS256"}}}
	mux := http.NewServeMux()
	mux.Handle("/.well-known/openid-configuration", disc)
	mux.Handle("/keys", disc)
	mux.HandleFunc("/auth", is.authorize)
	mux.HandleFunc("/token", is.token)
	is.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		is.mu.Lock()
		down := is.down
		is.mu.Unlock()
		if down {
			http.Error(w, "down", 503)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	disc.SetIssuer(is.srv.URL)
	t.Cleanup(is.srv.Close)
	return is
}

func (is *testIssuer) as(sub, email string, verified bool) {
	is.mu.Lock()
	defer is.mu.Unlock()
	is.sub, is.email, is.verified = sub, email, verified
}

// with sets the claims extra overrides (see testIssuer.extra).
func (is *testIssuer) with(extra map[string]any) {
	is.mu.Lock()
	defer is.mu.Unlock()
	is.extra = extra
}

func (is *testIssuer) named(name string) {
	is.mu.Lock()
	defer is.mu.Unlock()
	is.name = name
}

func (is *testIssuer) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") != testClientID || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" ||
		q.Get("code_challenge") == "" || q.Get("nonce") == "" || !strings.Contains(q.Get("scope"), "openid") {
		http.Error(w, "bad authorization request: "+r.URL.RawQuery, 400)
		return
	}
	code := fmt.Sprintf("code-%d", time.Now().UnixNano())
	is.mu.Lock()
	is.codes[code] = grant{nonce: q.Get("nonce"), challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri")}
	is.mu.Unlock()
	u, _ := url.Parse(q.Get("redirect_uri"))
	u.RawQuery = url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func (is *testIssuer) token(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id != testClientID || secret != testClientSecret {
		http.Error(w, `{"error":"invalid_client"}`, 401)
		return
	}
	is.mu.Lock()
	g, ok := is.codes[r.PostForm.Get("code")]
	delete(is.codes, r.PostForm.Get("code"))
	sub, email, verified, badNonce, name, extra := is.sub, is.email, is.verified, is.badNonce, is.name, is.extra
	is.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge || r.PostForm.Get("redirect_uri") != g.redirect {
		http.Error(w, `{"error":"invalid_grant"}`, 400)
		return
	}
	nonce := g.nonce
	if badNonce {
		nonce = "not-the-nonce"
	}
	c := map[string]any{
		"iss": is.srv.URL, "sub": sub, "aud": testClientID, "nonce": nonce,
		"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
		"email": email, "email_verified": verified,
	}
	if name != "" {
		c["name"] = name
	}
	for k, v := range extra {
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
	}
	claims, _ := json.Marshal(c)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"access_token": "at", "token_type": "Bearer", "expires_in": 3600,
		"id_token": oidctest.SignIDToken(is.key, "k1", "RS256", string(claims)),
	})
}

// oidcEnv is a test env whose server signs in through a testIssuer.
func oidcEnv(t *testing.T) (*env, *testIssuer, *httptest.Server) {
	e := newEnv(t)
	is := newTestIssuer(t)
	srv := httptest.NewServer((&api.Server{Svc: e.svc, OIDC: &api.OIDCConfig{
		Issuer: is.srv.URL, ClientID: testClientID, ClientSecret: testClientSecret, Name: "Test IdP",
	}}).Handler())
	t.Cleanup(srv.Close)
	return e, is, srv
}

var metaRefresh = regexp.MustCompile(`content="0;url=([^"]*)"`)

// browserSignIn runs the redirect dance in a cookie-keeping client and
// returns where the bounce page sends the browser, and the client.
func browserSignIn(t *testing.T, srv *httptest.Server, next string) (string, *http.Client) {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	res, err := c.Get(srv.URL + "/v1/auth/oidc/login?next=" + url.QueryEscape(next))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || res.Request.URL.Path != "/v1/auth/oidc/callback" {
		t.Fatalf("sign-in ended at %s: %d %s", res.Request.URL, res.StatusCode, body)
	}
	if res.Header.Get("Cache-Control") != "no-store" || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("bounce headers: %v", res.Header)
	}
	m := metaRefresh.FindStringSubmatch(string(body))
	if m == nil {
		t.Fatalf("no bounce in %s", body)
	}
	return strings.ReplaceAll(m[1], "&amp;", "&"), c
}

func sessionOf(t *testing.T, c *http.Client, srv *httptest.Server) string {
	u, _ := url.Parse(srv.URL)
	for _, ck := range c.Jar.Cookies(u) {
		if ck.Name == api.SessionCookie {
			return ck.Value
		}
	}
	return ""
}

func TestOIDCSignIn(t *testing.T) {
	e, is, srv := oidcEnv(t)
	ann, err := e.svc.Ctl.CreateIdentity(control.ServerAdmin, e.ws, "ann@example.com", "ann", 2 /* write */)
	if err != nil {
		t.Fatal(err)
	}

	// The sign-in page learns OIDC is on.
	res, _ := http.Get(srv.URL + "/v1/auth/methods")
	var m api.AuthMethods
	json.NewDecoder(res.Body).Decode(&m)
	res.Body.Close()
	if !m.OIDC || m.OIDCName != "Test IdP" {
		t.Fatalf("methods: %+v", m)
	}

	// An invited, verified email signs in and is sent on to next (query kept).
	is.as("sub-ann", "Ann@Example.com", true)
	to, c := browserSignIn(t, srv, "/device?code=ABCD-1234")
	if to != "/device?code=ABCD-1234" {
		t.Fatalf("bounce to %q", to)
	}
	sess := sessionOf(t, c, srv)
	if !strings.HasPrefix(sess, control.SessionPrefix) {
		t.Fatalf("session cookie %q", sess)
	}
	r := e.cookieDo(sess, "GET", "/v1/me", nil)
	if r.code != 200 || r.body["principal"] != "ann" || r.body["scope"] != "write" {
		t.Fatalf("me: %d %s", r.code, r.raw)
	}
	ss, _ := e.svc.Ctl.Sessions(e.ws)
	if len(ss) != 1 || ss[0].Method != control.SessionOIDC {
		t.Fatalf("sessions: %+v", ss)
	}

	// Later sign-ins match the bound subject, even after an email change.
	is.as("sub-ann", "ann@elsewhere.example", true)
	if to, c := browserSignIn(t, srv, ""); to != "/board" || sessionOf(t, c, srv) == "" {
		t.Fatalf("re-sign-in: %q", to)
	}

	// The name claim is stored, refreshed on a rename, and kept when a
	// sign-in carries none; people and identities show it only when known.
	// (ann was invited through the control DB, so she joins here.)
	if r := e.do(e.admin, "POST", "/v1/members", map[string]any{"principal": "ann"}); r.code >= 300 {
		t.Fatalf("add member: %d %s", r.code, r.raw)
	}
	for _, step := range []struct{ claim, want string }{
		{"Ann Example", "Ann Example"},
		{"Ann B. Example", "Ann B. Example"},
		{"", "Ann B. Example"},
	} {
		is.named(step.claim)
		if to, _ := browserSignIn(t, srv, ""); to != "/board" {
			t.Fatalf("sign-in with name %q: %q", step.claim, to)
		}
		if got := personName(t, e, "ann"); got != step.want {
			t.Fatalf("people name after %q: %v", step.claim, got)
		}
		r := e.do(e.admin, "GET", "/v1/identities", nil)
		if r.code != 200 || !strings.Contains(r.raw, `"name":"`+step.want+`"`) {
			t.Fatalf("identities after %q: %d %s", step.claim, r.code, r.raw)
		}
	}
	if got := personName(t, e, "root"); got != nil {
		t.Fatalf("token-only principal has a name: %v", got)
	}

	// Removing the person signs every browser of theirs out.
	if r := e.do(e.admin, "DELETE", "/v1/identities/"+ann.ID, nil); r.code != 204 {
		t.Fatalf("remove: %d %s", r.code, r.raw)
	}
	if r := e.cookieDo(sess, "GET", "/v1/me", nil); r.code != 401 {
		t.Fatalf("after removal: %d", r.code)
	}
}

// personName is principal's name in GET /v1/people?all=true: nil when the
// person is listed without one.
func personName(t *testing.T, e *env, principal string) any {
	t.Helper()
	r := e.do(e.admin, "GET", "/v1/people?all=true", nil)
	if r.code != 200 {
		t.Fatalf("people: %d %s", r.code, r.raw)
	}
	people, _ := r.body["people"].([]any)
	for _, p := range people {
		if p := p.(map[string]any); p["principal"] == principal {
			return p["name"]
		}
	}
	t.Fatalf("%s not in people: %s", principal, r.raw)
	return nil
}

// Microsoft Entra ID sends no email_verified; xms_edov (the email's domain
// is verified by the user's home tenant) vouches for the email instead
// (T-176).
func TestOIDCEntraVerifiedDomain(t *testing.T) {
	e, is, srv := oidcEnv(t)
	if _, err := e.svc.Ctl.CreateIdentity(control.ServerAdmin, e.ws, "ann@example.com", "ann", 2); err != nil {
		t.Fatal(err)
	}
	is.as("sub-ann", "ann@example.com", false)
	is.with(map[string]any{"email_verified": nil, "xms_edov": true})
	to, c := browserSignIn(t, srv, "/board")
	if to != "/board" {
		t.Fatalf("bounce to %q", to)
	}
	if r := e.cookieDo(sessionOf(t, c, srv), "GET", "/v1/me", nil); r.code != 200 || r.body["principal"] != "ann" {
		t.Fatalf("me: %d %s", r.code, r.raw)
	}
}

func TestOIDCNotInvited(t *testing.T) {
	e, is, srv := oidcEnv(t)
	if _, err := e.svc.Ctl.CreateIdentity(control.ServerAdmin, e.ws, "ann@example.com", "ann", 2); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, sub, email string
		verified         bool
		extra            map[string]any
	}{
		{"uninvited", "sub-x", "mallory@example.com", true, nil},
		{"unverified", "sub-ann", "ann@example.com", false, nil},
		{"no email_verified", "sub-ann", "ann@example.com", false, map[string]any{"email_verified": nil}},
		{"xms_edov false", "sub-ann", "ann@example.com", false, map[string]any{"email_verified": nil, "xms_edov": false}},
		{"uninvited xms_edov", "sub-x", "mallory@example.com", false, map[string]any{"email_verified": nil, "xms_edov": true}},
	} {
		is.as(c.sub, c.email, c.verified)
		is.with(c.extra)
		to, cl := browserSignIn(t, srv, "/board")
		if to != "/signin?error=not_invited" || sessionOf(t, cl, srv) != "" {
			t.Fatalf("%s: bounce %q", c.name, to)
		}
	}
	// Bind ann, then another account claiming her email is refused.
	is.with(nil)
	is.as("sub-ann", "ann@example.com", true)
	browserSignIn(t, srv, "/board")
	is.as("sub-imposter", "ann@example.com", true)
	if to, _ := browserSignIn(t, srv, "/board"); to != "/signin?error=not_invited" {
		t.Fatalf("second subject: %q", to)
	}
	if ss, _ := e.svc.Ctl.Sessions(e.ws); len(ss) != 1 {
		t.Fatalf("sessions: %+v", ss)
	}
}

func TestOIDCRejectsTampering(t *testing.T) {
	e, is, srv := oidcEnv(t)
	e.svc.Ctl.CreateIdentity(control.ServerAdmin, e.ws, "ann@example.com", "ann", 2)
	is.as("sub-ann", "ann@example.com", true)
	noFollow := func(jar http.CookieJar) *http.Client {
		return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	callback := func(c *http.Client, query string) string {
		res, err := c.Get(srv.URL + "/v1/auth/oidc/callback?" + query)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		m := metaRefresh.FindStringSubmatch(string(b))
		if m == nil {
			t.Fatalf("callback %s: %d %s", query, res.StatusCode, b)
		}
		return m[1]
	}

	// No sign-in in progress (no state cookie).
	jar, _ := cookiejar.New(nil)
	if to := callback(noFollow(jar), "code=x&state=y"); to != "/signin?error=failed" {
		t.Fatalf("no cookie: %q", to)
	}

	// Start a sign-in, then come back with the wrong state.
	start := func() (*http.Client, url.Values) {
		jar, _ := cookiejar.New(nil)
		c := noFollow(jar)
		res, err := c.Get(srv.URL + "/v1/auth/oidc/login")
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		ck := res.Header.Get("Set-Cookie")
		if res.StatusCode != 302 || !strings.Contains(ck, "cutie_oidc=") || !strings.Contains(ck, "SameSite=Lax") || !strings.Contains(ck, "HttpOnly") {
			t.Fatalf("login: %d %q", res.StatusCode, ck)
		}
		// Let the issuer approve, but stop before the callback.
		res, err = c.Get(res.Header.Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		u, _ := url.Parse(res.Header.Get("Location"))
		return c, u.Query()
	}
	c, q := start()
	good := q.Get("state")
	q.Set("state", "forged")
	if to := callback(c, q.Encode()); to != "/signin?error=failed" {
		t.Fatalf("bad state: %q", to)
	}
	// The state cookie is single-use: replaying the right state fails too.
	q.Set("state", good)
	if to := callback(c, q.Encode()); to != "/signin?error=failed" {
		t.Fatalf("replayed callback: %q", to)
	}

	// An ID token with the wrong nonce is refused.
	is.mu.Lock()
	is.badNonce = true
	is.mu.Unlock()
	c, q = start()
	if to := callback(c, q.Encode()); to != "/signin?error=failed" {
		t.Fatalf("bad nonce: %q", to)
	}
	is.mu.Lock()
	is.badNonce = false
	is.mu.Unlock()

	// The provider reports the user cancelled.
	c, q = start()
	if to := callback(c, url.Values{"error": {"access_denied"}, "state": {q.Get("state")}}.Encode()); to != "/signin?error=denied" {
		t.Fatalf("denied: %q", to)
	}
	if ss, _ := e.svc.Ctl.Sessions(e.ws); len(ss) != 0 {
		t.Fatalf("a failed sign-in made a session: %+v", ss)
	}

	// next can't leave the site.
	for _, next := range []string{"//evil.example/x", "https://evil.example", "/\\evil.example", "/signin", "board"} {
		jar, _ := cookiejar.New(nil)
		res, _ := noFollow(jar).Get(srv.URL + "/v1/auth/oidc/login?next=" + url.QueryEscape(next))
		res.Body.Close()
		ck, _ := http.ParseSetCookie(res.Header.Get("Set-Cookie"))
		b, _ := base64.RawURLEncoding.DecodeString(ck.Value)
		var st struct{ Next string }
		json.Unmarshal(b, &st)
		if st.Next != "/board" {
			t.Fatalf("next %q kept as %q", next, st.Next)
		}
	}
}

func TestOIDCUnconfigured(t *testing.T) {
	e := newEnv(t)
	if r := e.do("", "GET", "/v1/auth/methods", nil); r.code != 200 || r.raw != "{}\n" {
		t.Fatalf("methods: %d %q", r.code, r.raw)
	}
	for _, p := range []string{"/v1/auth/oidc/login", "/v1/auth/oidc/callback?code=x&state=y"} {
		if r := e.do("", "GET", p, nil); r.code != 404 {
			t.Fatalf("%s: %d", p, r.code)
		}
	}
}

// A provider that is down at startup doesn't stop the server; sign-in
// fails cleanly and works once the provider answers.
func TestOIDCLazyDiscovery(t *testing.T) {
	e, is, srv := oidcEnv(t)
	e.svc.Ctl.CreateIdentity(control.ServerAdmin, e.ws, "ann@example.com", "ann", 2)
	is.as("sub-ann", "ann@example.com", true)
	is.mu.Lock()
	is.down = true
	is.mu.Unlock()
	res, err := http.Get(srv.URL + "/v1/auth/oidc/login")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if m := metaRefresh.FindStringSubmatch(string(body)); m == nil || m[1] != "/signin?error=failed" {
		t.Fatalf("provider down: %d %s", res.StatusCode, body)
	}
	is.mu.Lock()
	is.down = false
	is.mu.Unlock()
	if to, c := browserSignIn(t, srv, "/board"); to != "/board" || sessionOf(t, c, srv) == "" {
		t.Fatalf("after recovery: %q", to)
	}
}
