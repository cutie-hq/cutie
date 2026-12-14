package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/model"
	"github.com/cutie-hq/cutie/internal/tenant"
	"github.com/cutie-hq/cutie/internal/ui"
)

func TestSnapshot(t *testing.T) {
	e := newEnv(t)
	e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "A", "labels": []string{"area:web"}, "status": "todo", "priority": 1})
	e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "B", "depends_on": []string{"T-1"}})
	if r := e.do(e.agent, "POST", "/v1/claim", map[string]any{"status": "todo"}); r.code != 200 {
		t.Fatalf("claim: %d %s", r.code, r.raw)
	}

	r := e.do(e.read, "GET", "/v1/snapshot", nil)
	if r.code != 200 {
		t.Fatalf("snapshot: %d %s", r.code, r.raw)
	}
	var snap struct {
		Seq           uint64 `json:"seq"`
		Labels        []string
		Statuses      []model.Status
		WorkspaceName string `json:"workspace_name"`
		Version       string `json:"version"`
		Me            api.Me
		Tickets       []struct {
			N         uint32
			Title     string
			StatusID  uint16   `json:"status_id"`
			Labels    []string `json:"labels"`
			DependsOn []uint32 `json:"depends_on"`
			Version   uint64
			Lease     *struct {
				Holder     string    `json:"holder"`
				AcquiredAt time.Time `json:"acquired_at"`
				RenewedAt  time.Time `json:"renewed_at"`
			}
		}
	}
	if err := json.Unmarshal([]byte(r.raw), &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Seq == 0 || len(snap.Tickets) != 2 || len(snap.Statuses) == 0 {
		t.Fatalf("snapshot shape: %+v", snap)
	}
	if snap.Version == "" {
		t.Fatalf("snapshot has no version")
	}
	if snap.Me.Scope != "read" || snap.Me.Principal != "viewer" || snap.WorkspaceName != "acme" {
		t.Fatalf("me: %+v", snap.Me)
	}
	a, b := snap.Tickets[0], snap.Tickets[1]
	if a.Lease == nil || a.Lease.Holder != "agent-1" || a.Lease.AcquiredAt.IsZero() || !a.Lease.RenewedAt.Equal(a.Lease.AcquiredAt) {
		t.Fatalf("lease missing: %+v", a.Lease)
	}
	if len(a.Labels) != 1 || a.Labels[0] != "area:web" || len(b.DependsOn) != 1 || b.DependsOn[0] != 1 {
		t.Fatalf("rows: %+v %+v", a, b)
	}

	// The cursor is the same one /v1/changes reports, so a client can follow from it.
	c := e.do(e.read, "GET", "/v1/changes?since=0&limit=1000", nil)
	if got := uint64(c.body["cursor"].(float64)); got != snap.Seq {
		t.Fatalf("snapshot seq %d, changes cursor %d", snap.Seq, got)
	}

	// Large responses are gzipped when the client asks.
	req, _ := http.NewRequest("GET", e.srv.URL+"/v1/snapshot", nil)
	req.Header.Set("Authorization", "Bearer "+e.read)
	req.Header.Set("Accept-Encoding", "gzip")
	res, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("snapshot not compressed: %v", res.Header)
	}
}

// cookieDo sends a request authenticated only by the session cookie.
func (e *env) cookieDo(cookie, method, path string, body any, hdr ...string) resp {
	return e.do("", method, path, body, append([]string{"Cookie", api.SessionCookie + "=" + cookie}, hdr...)...)
}

// signIn exchanges a token for a session (POST /v1/session) and returns
// the session id the cookie carries.
func (e *env) signIn(t *testing.T, tok string) string {
	t.Helper()
	r := e.do("", "POST", "/v1/session", map[string]any{"token": tok}, "Sec-Fetch-Site", "same-origin")
	if r.code != 200 {
		t.Fatalf("sign-in: %d %s", r.code, r.raw)
	}
	c, err := http.ParseSetCookie(r.header.Get("Set-Cookie"))
	if err != nil || c.Name != api.SessionCookie {
		t.Fatalf("session cookie: %q %v", r.header.Get("Set-Cookie"), err)
	}
	return c.Value
}

func TestSessionCookie(t *testing.T) {
	e := newEnv(t)
	same := []string{"Sec-Fetch-Site", "same-origin"}

	// Signing in is itself same-origin only (login CSRF).
	if r := e.do("", "POST", "/v1/session", map[string]any{"token": e.agent}); r.code != 403 {
		t.Fatalf("cross-site sign-in: %d", r.code)
	}
	if r := e.do("", "POST", "/v1/session", map[string]any{"token": "cutie_bogus"}, same...); r.code != 401 {
		t.Fatalf("bad token sign-in: %d", r.code)
	}
	r := e.do("", "POST", "/v1/session", map[string]any{"token": e.agent}, same...)
	if r.code != 200 || r.body["principal"] != "agent-1" {
		t.Fatalf("sign-in: %d %s", r.code, r.raw)
	}
	sc := r.header.Get("Set-Cookie")
	for _, want := range []string{api.SessionCookie + "=" + control.SessionPrefix, "HttpOnly", "SameSite=Strict", "Path=/"} {
		if !strings.Contains(sc, want) {
			t.Fatalf("cookie %q missing %q", sc, want)
		}
	}
	// The cookie carries a session id, never the token.
	if strings.Contains(sc, e.agent) {
		t.Fatalf("cookie holds the token: %q", sc)
	}
	c, _ := http.ParseSetCookie(sc)
	sess := c.Value

	// Reads work from the cookie alone.
	if r := e.cookieDo(sess, "GET", "/v1/me", nil); r.code != 200 || r.body["principal"] != "agent-1" {
		t.Fatalf("cookie read: %d %s", r.code, r.raw)
	}
	// A cookie holding a raw token (an older server's) is refused.
	if r := e.cookieDo(e.agent, "GET", "/v1/me", nil); r.code != 401 {
		t.Fatalf("token in the cookie: %d", r.code)
	}
	// Writes need proof they came from this site.
	if r := e.cookieDo(sess, "POST", "/v1/tickets", map[string]any{"title": "x"}); r.code != 403 {
		t.Fatalf("cookie write without fetch metadata: %d", r.code)
	}
	if r := e.cookieDo(sess, "POST", "/v1/tickets", map[string]any{"title": "x"}, "Sec-Fetch-Site", "cross-site"); r.code != 403 {
		t.Fatalf("cross-site cookie write: %d", r.code)
	}
	if r := e.cookieDo(sess, "POST", "/v1/tickets", map[string]any{"title": "x"}, "Origin", "https://evil.example"); r.code != 403 {
		t.Fatalf("foreign-origin cookie write: %d", r.code)
	}
	if r := e.cookieDo(sess, "POST", "/v1/tickets", map[string]any{"title": "x"}, same...); r.code != 201 {
		t.Fatalf("same-site cookie write: %d %s", r.code, r.raw)
	}
	host := strings.TrimPrefix(e.srv.URL, "http://")
	if r := e.cookieDo(sess, "POST", "/v1/tickets", map[string]any{"title": "y"}, "Origin", "http://"+host); r.code != 201 {
		t.Fatalf("matching-origin cookie write: %d %s", r.code, r.raw)
	}
	// Bearer clients are unaffected by the cookie rules.
	if r := e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "z"}); r.code != 201 {
		t.Fatalf("bearer write: %d", r.code)
	}
	// The cookie is for the web UI only; MCP stays bearer-only.
	mcpSrv := httptest.NewServer((&api.Server{Svc: e.svc, MCP: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {})}).Handler())
	defer mcpSrv.Close()
	for _, auth := range []struct {
		hdr  string
		val  string
		want int
	}{{"Cookie", api.SessionCookie + "=" + sess, 401}, {"Authorization", "Bearer " + e.agent, 200}} {
		req, _ := http.NewRequest("POST", mcpSrv.URL+"/mcp", strings.NewReader("{}"))
		req.Header.Set(auth.hdr, auth.val)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != auth.want {
			t.Fatalf("mcp via %s: %d, want %d", auth.hdr, res.StatusCode, auth.want)
		}
	}

	r = e.cookieDo(sess, "DELETE", "/v1/session", nil, same...)
	if r.code != 204 || !strings.Contains(r.header.Get("Set-Cookie"), "Max-Age=0") {
		t.Fatalf("sign-out: %d %v", r.code, r.header)
	}
	// Signing out ended the session on the server: a kept cookie is dead.
	if r := e.cookieDo(sess, "GET", "/v1/me", nil); r.code != 401 {
		t.Fatalf("cookie after sign-out: %d", r.code)
	}
	// The token itself is unaffected.
	if r := e.do(e.agent, "GET", "/v1/me", nil); r.code != 200 {
		t.Fatalf("token after sign-out: %d", r.code)
	}
}

type frame struct {
	Type    string        `json:"type"`
	Cursor  uint64        `json:"cursor"`
	Events  []model.Event `json:"events"`
	Message string        `json:"message"`
}

func dialWS(t *testing.T, base, tok, query string, hdr http.Header) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	if hdr == nil {
		hdr = http.Header{}
	}
	if tok != "" {
		hdr.Set("Authorization", "Bearer "+tok)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+"/v1/ws"+query, &websocket.DialOptions{HTTPHeader: hdr})
}

func readFrame(t *testing.T, c *websocket.Conn) frame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	var f frame
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestWebSocketStream(t *testing.T) {
	e := newEnv(t)
	e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "before"})
	last := uint64(e.do(e.read, "GET", "/v1/snapshot", nil).body["seq"].(float64))

	c, _, err := dialWS(t, e.srv.URL, e.read, fmt.Sprintf("?since=%d", last), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if f := readFrame(t, c); f.Type != "hello" || f.Cursor != last {
		t.Fatalf("hello: %+v", f)
	}
	e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "after"})
	f := readFrame(t, c)
	if f.Type != "events" || len(f.Events) == 0 || f.Events[0].Type != model.EvTicketCreated || f.Events[0].Seq != last+1 || f.Events[0].ID != "T-2" {
		t.Fatalf("events: %+v", f)
	}

	// Resuming from a cursor with the wrong timestamp is a history reset.
	bad, _, err := dialWS(t, e.srv.URL, e.read, fmt.Sprintf("?since=%d&since_ts=%s", last, time.Unix(1, 0).UTC().Format(time.RFC3339Nano)), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer bad.CloseNow()
	if f := readFrame(t, bad); f.Type != "reset" {
		t.Fatalf("want reset, got %+v", f)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, err = bad.Read(ctx)
	if websocket.CloseStatus(err) != 4410 {
		t.Fatalf("reset close status: %v", err)
	}
}

func TestWebSocketWaitsForInFlightCursor(t *testing.T) {
	e := newEnv(t)
	e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "one"})
	last := uint64(e.do(e.read, "GET", "/v1/snapshot", nil).body["seq"].(float64))

	// A snapshot can be one group commit ahead of the log. Resuming from
	// such a cursor waits for the commit rather than resetting.
	// The goroutine is joined on every exit path, ahead of the cleanup that
	// closes the server (T-156, T-159).
	errc := make(chan error, 1)
	go func() {
		time.Sleep(300 * time.Millisecond)
		for _, title := range []string{"two", "three"} {
			r, err := e.doErr(e.agent, "POST", "/v1/tickets", map[string]any{"title": title})
			if err == nil && r.code != 201 {
				err = fmt.Errorf("create %s: %d %s", title, r.code, r.raw)
			}
			if err != nil {
				errc <- err
				return
			}
		}
		errc <- nil
	}()
	defer func() {
		if err := <-errc; err != nil {
			t.Errorf("background create: %v", err)
		}
	}()
	c, _, err := dialWS(t, e.srv.URL, e.read, fmt.Sprintf("?since=%d", last+1), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if f := readFrame(t, c); f.Type != "hello" || f.Cursor != last+1 {
		t.Fatalf("hello: %+v", f)
	}
	f := readFrame(t, c)
	if f.Type != "events" || f.Events[0].Seq != last+2 {
		t.Fatalf("expected to resume after seq %d: %+v", last+1, f)
	}
}

func TestWebSocketAuth(t *testing.T) {
	e := newEnv(t)
	if _, res, err := dialWS(t, e.srv.URL, "", "", nil); err == nil || res == nil || res.StatusCode != 401 {
		t.Fatalf("anonymous dial: %v %v", err, res)
	}
	sess := e.signIn(t, e.read)
	// A cookie-authenticated upgrade from another site is refused.
	hdr := http.Header{"Cookie": {api.SessionCookie + "=" + sess}, "Origin": {"https://evil.example"}}
	if _, res, err := dialWS(t, e.srv.URL, "", "", hdr); err == nil || res == nil || res.StatusCode != 403 {
		t.Fatalf("cross-site cookie dial: %v %v", err, res)
	}
	hdr = http.Header{"Cookie": {api.SessionCookie + "=" + sess}, "Sec-Fetch-Site": {"same-origin"}}
	c, _, err := dialWS(t, e.srv.URL, "", "", hdr)
	if err != nil {
		t.Fatalf("same-site cookie dial: %v", err)
	}
	defer c.CloseNow()
	if f := readFrame(t, c); f.Type != "hello" {
		t.Fatalf("hello: %+v", f)
	}
}

func TestWebSocketStopsOnRevocation(t *testing.T) {
	e := newEnv(t)
	a, err := e.svc.Ctl.Authenticate(e.read)
	if err != nil {
		t.Fatal(err)
	}
	tok, info, err := e.svc.Ctl.CreateToken(a.Workspace, "browser", model.ScopeRead)
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := dialWS(t, e.srv.URL, tok, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if f := readFrame(t, c); f.Type != "hello" {
		t.Fatalf("hello: %+v", f)
	}
	if err := e.svc.Ctl.RevokeToken(control.ServerAdmin, a.Workspace, info.ID); err != nil {
		t.Fatal(err)
	}
	// The next event must not reach the revoked session.
	e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "secret"})
	if f := readFrame(t, c); f.Type != "error" {
		t.Fatalf("want error frame after revocation, got %+v", f)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := c.Read(ctx); websocket.CloseStatus(err) != 4401 {
		t.Fatalf("close status after revocation: %v", err)
	}
}

// Revoking a session (an admin, from another browser) closes that
// browser's open stream.
func TestWebSocketStopsOnSessionRevoke(t *testing.T) {
	e := newEnv(t)
	sess := e.signIn(t, e.read)
	hdr := http.Header{"Cookie": {api.SessionCookie + "=" + sess}, "Sec-Fetch-Site": {"same-origin"}}
	c, _, err := dialWS(t, e.srv.URL, "", "", hdr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if f := readFrame(t, c); f.Type != "hello" {
		t.Fatalf("hello: %+v", f)
	}
	if err := e.svc.Ctl.RevokeSession(control.ServerAdmin, e.ws, control.SessionID(sess)); err != nil {
		t.Fatal(err)
	}
	e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "secret"})
	if f := readFrame(t, c); f.Type != "error" {
		t.Fatalf("want error frame after revocation, got %+v", f)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := c.Read(ctx); websocket.CloseStatus(err) != 4401 {
		t.Fatalf("close status after revocation: %v", err)
	}
}

func TestWebSocketClosesOnShutdown(t *testing.T) {
	dir := t.TempDir()
	ctl, err := control.Open(filepath.Join(dir, "system.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ctl.Close()
	reg, err := tenant.NewRegistry(dir, tenant.Options{})
	if err != nil {
		t.Fatal(err)
	}
	w, _ := ctl.CreateWorkspace("acme")
	tok, _, _ := ctl.CreateToken(w.ID, "viewer", model.ScopeRead)
	srv := httptest.NewServer((&api.Server{Svc: &api.Service{Ctl: ctl, Reg: reg}}).Handler())
	defer srv.Close()

	c, _, err := dialWS(t, srv.URL, tok, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	readFrame(t, c) // hello
	reg.Close()     // unloads every workspace, closing their hubs
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, err = c.Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusServiceRestart {
		t.Fatalf("want 1012 on unload, got %v", err)
	}
}

func TestUIRoutes(t *testing.T) {
	e := newEnv(t)
	s := httptest.NewServer((&api.Server{Svc: &api.Service{}, UI: ui.Handler()}).Handler())
	defer s.Close()
	get := func(p string) (int, string) {
		res, err := http.Get(s.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode, res.Header.Get("Content-Type")
	}
	// Client-side routes get the app (or the "not built" page) as HTML.
	for _, p := range []string{"/", "/board", "/list/anything"} {
		if code, ct := get(p); code != 200 || !strings.HasPrefix(ct, "text/html") {
			t.Fatalf("%s: %d %s", p, code, ct)
		}
	}
	// The API keeps its JSON 404s.
	if code, ct := get("/v1/nope"); code != 404 || !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("/v1/nope: %d %s", code, ct)
	}
	// So does discovery: a server not offering MCP OAuth (T-169) must not
	// answer an MCP client's metadata probe with the app's HTML.
	if code, ct := get("/.well-known/oauth-authorization-server"); code != 404 || !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("/.well-known: %d %s", code, ct)
	}
	// Without a UI mounted, / is an API 404 as before.
	if r := e.do("", "GET", "/board", nil); r.code != 404 {
		t.Fatalf("no UI: %d", r.code)
	}
}

// TestHSTS: qt serve sends Strict-Transport-Security on every response to a
// secure request (TLS, or X-Forwarded-Proto: https from a TLS proxy), and
// never over plain HTTP or for localhost or an IP address (T-210).
func TestHSTS(t *testing.T) {
	e := newEnv(t)
	h := (&api.Server{Svc: e.svc, UI: ui.Handler()}).Handler()
	get := func(url, path, tok string, hdr ...string) (int, string) {
		t.Helper()
		r := httptest.NewRequest("GET", url+path, nil) // an https:// url sets r.TLS
		if tok != "" {
			r.Header.Set("Authorization", "Bearer "+tok)
		}
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Header().Get("Strict-Transport-Security")
	}
	// Every surface: the API (and its errors), health, the SPA.
	for _, c := range []struct {
		path, tok string
		code      int
	}{{"/v1/me", e.agent, 200}, {"/v1/me", "", 401}, {"/v1/nope", "", 404}, {"/healthz", "", 200}, {"/board", "", 200}} {
		for _, via := range []struct {
			url string
			hdr []string
		}{{"https://cutie.example.com", nil}, {"http://cutie.example.com", []string{"X-Forwarded-Proto", "https"}}} {
			code, v := get(via.url, c.path, c.tok, via.hdr...)
			if code != c.code || v != "max-age=31536000" {
				t.Fatalf("%s%s %v: %d %q", via.url, c.path, via.hdr, code, v)
			}
		}
	}
	// Plain HTTP gets none, whatever the host.
	for _, xfp := range []string{"", "http"} {
		if _, v := get("http://cutie.example.com", "/v1/me", e.agent, "X-Forwarded-Proto", xfp); v != "" {
			t.Fatalf("plain http (X-Forwarded-Proto %q): %q", xfp, v)
		}
	}
	// Nor does a secure request to localhost or an IP address: HSTS would
	// pin every port of that host.
	for _, host := range []string{"localhost", "localhost:8080", "LocalHost.", "app.localhost:5180", "127.0.0.1:8080", "10.0.0.5", "[::1]:8080"} {
		if _, v := get("https://"+host, "/healthz", ""); v != "" {
			t.Fatalf("https://%s: %q", host, v)
		}
		if _, v := get("http://"+host, "/healthz", "", "X-Forwarded-Proto", "https"); v != "" {
			t.Fatalf("http://%s behind TLS: %q", host, v)
		}
	}
}
