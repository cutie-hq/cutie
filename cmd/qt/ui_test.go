package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// uiClient opens url (a printed key URL) and returns a client that sends
// the cookie it set, the cookie, and the base URL.
func uiClient(t *testing.T, keyURL string) (*http.Client, *http.Cookie, string) {
	t.Helper()
	noFollow := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := (&http.Client{CheckRedirect: noFollow}).Get(keyURL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther || len(res.Cookies()) != 1 {
		t.Fatalf("key: %s %v", res.Status, res.Cookies())
	}
	c := res.Cookies()[0]
	base := keyURL[:strings.Index(keyURL, "/?key=")]
	return &http.Client{CheckRedirect: noFollow, Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		r.AddCookie(c)
		return http.DefaultTransport.RoundTrip(r)
	})}, c, base
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// qt ui against a real daemon (T-199): loopback by default, the UI and the
// API through the guard, the actor set by qt ui whatever the browser sends,
// the daemon's own endpoints not forwarded, live changes over /v1/ws, and
// the daemon kept up while a tab is open, even with a short idle exit.
func TestUIServesLocalBoard(t *testing.T) {
	repo, db := initBoard(t)
	var out, errb bytes.Buffer
	u, err := startUI(db, "anna", "127.0.0.1:0", &out, &errb)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { u.close() })
	if a := u.ln.Addr().(*net.TCPAddr); !a.IP.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatalf("listens on %s", a)
	}
	if errb.Len() != 0 || !strings.Contains(out.String(), u.url) || !strings.HasPrefix(u.url, "http://127.0.0.1:") {
		t.Fatalf("printed %q, warned %q", out.String(), errb.String())
	}
	c, cookie, base := uiClient(t, u.url)
	get := func(path string, hdr ...string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest("GET", base+path, nil)
		for i := 0; i < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		res, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res, string(b)
	}

	if res, body := get("/board"); res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("/board: %s %s", res.Status, body)
	}
	res, body := get("/v1/me", "X-Cutie-As", "mallory", "Authorization", "Bearer cutie_forged")
	var me struct {
		Principal string `json:"principal"`
		Scope     string `json:"scope"`
		Local     bool   `json:"local"`
	}
	if json.Unmarshal([]byte(body), &me); res.StatusCode != 200 || me.Principal != "anna" || me.Scope != "admin" || !me.Local {
		t.Fatalf("/v1/me: %s %s", res.Status, body)
	}
	for _, p := range []string{"/local/info", "/mcp"} {
		if res, body := get(p); strings.Contains(body, `"pid"`) || strings.Contains(res.Header.Get("Content-Type"), "json") {
			t.Fatalf("%s reached the daemon: %s %s", p, res.Status, body)
		}
	}

	// A short idle exit, and no daemon: the WebSocket starts one (the
	// proxy's retry) and keeps it up while it is open.
	t.Setenv("CUTIE_TEST_MAIN", "1") // a daemon spawned from this process runs qt
	t.Setenv("CUTIE_DAEMON_IDLE", "300ms")
	stopDaemon(db)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+"/v1/ws", &websocket.DialOptions{
		HTTPHeader: http.Header{"Cookie": {cookie.String()}, "Origin": {base}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if _, m, err := ws.Read(ctx); err != nil || !strings.Contains(string(m), `"hello"`) {
		t.Fatalf("hello: %s %v", m, err)
	}
	time.Sleep(1200 * time.Millisecond)
	if !lockHeld(t, db) {
		t.Fatal("the daemon idled out under an open /v1/ws")
	}
	qtIn(t, repo, nil, "", "new", "made while the tab is open").ok(t, "new")
	for {
		_, m, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("no change over /v1/ws: %v", err)
		}
		if strings.Contains(string(m), "made while the tab is open") {
			break
		}
	}
}

// Off loopback, qt ui warns before it serves, and prints a URL another
// machine can open; the guard takes this machine's addresses.
func TestUIWarnsOffLoopback(t *testing.T) {
	_, db := initBoard(t)
	var out, errb bytes.Buffer
	u, err := startUI(db, "anna", "0.0.0.0:0", &out, &errb)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { u.close() })
	w := errb.String()
	for _, s := range []string{"NOT on loopback", "reachable from the network", "ADMIN", "NOT encrypted", "in clear"} {
		if !strings.Contains(w, s) {
			t.Fatalf("warning lacks %q:\n%s", s, w)
		}
	}
	// One URL per network IPv4 address, and the one this machine opens.
	port := strconv.Itoa(u.ln.Addr().(*net.TCPAddr).Port)
	if !strings.HasPrefix(u.url, "http://127.0.0.1:"+port+"/") || !strings.Contains(out.String(), "On this machine: "+u.url+"\n") {
		t.Fatalf("opens %q, printed %q", u.url, out.String())
	}
	as, _ := net.InterfaceAddrs()
	for _, a := range as {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
			if !strings.Contains(out.String(), "  http://"+n.IP.String()+":"+port+"/?key=") {
				t.Fatalf("no URL for %s in %q", n.IP, out.String())
			}
		}
	}
	if c, _, base := uiClient(t, u.url); c == nil || !strings.HasPrefix(base, "http://127.0.0.1:") {
		t.Fatalf("base %q", base)
	}
}

// A repo on a server has the server's own UI.
func TestUIOnServer(t *testing.T) {
	localEnv(t)
	repo := newRepo(t, "")
	r := qtIn(t, repo, []string{"CUTIE_URL=http://127.0.0.1:9", "CUTIE_TOKEN=cutie_x"}, "", "ui", "--no-open")
	if r.code == 0 || !strings.Contains(r.err, "this repo uses a server (http://127.0.0.1:9)") {
		t.Fatalf("%+v", r)
	}
}
