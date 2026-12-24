package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/client"
	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/mcp"
	"github.com/cutie-hq/cutie/internal/model"
	"github.com/cutie-hq/cutie/internal/tenant"
)

// hostedEnv is a server (API and MCP) with projects T and OPS and an admin
// token for root; the user config lives in a temp dir. opts adjust the
// server before it starts.
func hostedEnv(t *testing.T, opts ...func(*api.Server)) (srvURL, tok string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("CUTIE_URL", "")
	t.Setenv("CUTIE_TOKEN", "")
	dir := t.TempDir()
	ctl, err := control.Open(filepath.Join(dir, "system.db"))
	if err != nil {
		t.Fatal(err)
	}
	reg, err := tenant.NewRegistry(dir, tenant.Options{})
	if err != nil {
		t.Fatal(err)
	}
	w, _ := ctl.CreateWorkspace("acme")
	tok, _, _ = ctl.CreateToken(w.ID, "root", model.ScopeAdmin)
	svc := &api.Service{Ctl: ctl, Reg: reg}
	a := model.Actor{Workspace: w.ID, Name: "root", Scope: model.ScopeAdmin}
	for _, p := range []string{"T", "OPS"} {
		if _, err := svc.Write(context.Background(), a, model.ScopeAdmin, "", func(tx *engine.Tx) (any, error) {
			return tx.CreateProject(&engine.ProjectInput{Prefix: p, Name: p})
		}); err != nil {
			t.Fatal(err)
		}
	}
	s := &api.Server{Svc: svc, MCP: mcp.Handler(svc, nil)}
	for _, o := range opts {
		o(s)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); reg.Close(); ctl.Close() })
	return srv.URL, tok
}

// run executes cmd with args and stdin, returning stdout, stderr and the
// error.
func run(cmd *cobra.Command, stdin string, args ...string) (string, string, error) {
	var o, e bytes.Buffer
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&o)
	cmd.SetErr(&e)
	cmd.SetArgs(args)
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	err := cmd.Execute()
	return o.String(), e.String(), err
}

func TestAuthLoginGetLogout(t *testing.T) {
	srvURL, tok := hostedEnv(t)
	// A bad token, or a project the server doesn't have, saves nothing.
	if _, _, err := run(authCmd(), "cutie_bogus", "login", "--url", srvURL, "--token-stdin"); err == nil || !strings.Contains(err.Error(), "unauthorized") {
		t.Fatalf("bad token: %v", err)
	}
	if _, _, err := run(authCmd(), tok, "login", "--url", srvURL, "--token-stdin", "--project", "nope"); err == nil || !strings.Contains(err.Error(), "projects: T, OPS") {
		t.Fatalf("bad project: %v", err)
	}
	if _, _, err := run(authCmd(), "", "status"); err != errNotLoggedIn {
		t.Fatalf("nothing saved yet: %v", err)
	}
	out, _, err := run(authCmd(), tok, "login", "--url", srvURL+"/", "--token-stdin", "--project", "ops")
	if err != nil || !strings.HasPrefix(out, "Logged in to "+srvURL+" as root (workspace ws_") || !strings.HasSuffix(out, ", scope admin); default project OPS\n") {
		t.Fatalf("login: %q %v", out, err)
	}
	path, _ := configPath()
	// Windows has no file modes: only the read-only bit maps to one.
	if fi, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600) {
		t.Fatalf("config mode: %v %v", fi, err)
	}
	out, _, err = run(authCmd(), "", "status")
	if err != nil || !strings.Contains(out, "principal  root") || !strings.Contains(out, "project    OPS") ||
		!strings.Contains(out, "token      "+client.MaskToken(tok)) || strings.Contains(out, tok) {
		t.Fatalf("get: %q %v", out, err)
	}
	if out, _, err = run(authCmd(), "", "logout"); err != nil || !strings.Contains(out, "Logged out of "+srvURL) {
		t.Fatalf("logout: %q %v", out, err)
	}
	if _, _, err := run(authCmd(), "", "status"); err != errNotLoggedIn {
		t.Fatalf("after logout: %v", err)
	}
}

// Signing in again to the same URL without --project keeps the saved
// project; an empty --project clears it, and another URL starts without one.
func TestAuthLoginKeepsProject(t *testing.T) {
	otherURL, otherTok := hostedEnv(t)
	srvURL, tok := hostedEnv(t) // its config dir is the one in use
	login := func(tok string, args ...string) string {
		t.Helper()
		out, _, err := run(authCmd(), tok, append([]string{"login", "--token-stdin"}, args...)...)
		if err != nil {
			t.Fatalf("login %v: %v", args, err)
		}
		return out
	}
	project := func() string {
		t.Helper()
		g, err := loadGlobal()
		if err != nil || g.login() == nil {
			t.Fatalf("config: %v", err)
		}
		return g.login().Project
	}
	login(tok, "--url", srvURL, "--project", "ops")
	if out := login(tok, "--url", srvURL+"/"); !strings.HasSuffix(out, "; default project OPS\n") || project() != "OPS" {
		t.Fatalf("same URL dropped the project: %q %q", out, project())
	}
	if login(tok, "--url", srvURL, "--project", ""); project() != "" {
		t.Fatalf("--project '' kept %q", project())
	}
	login(tok, "--url", srvURL, "--project", "T")
	if login(otherTok, "--url", otherURL); project() != "" {
		t.Fatalf("another URL carried over %q", project())
	}
	// A saved project the server no longer has doesn't fail the login.
	login(tok, "--url", srvURL, "--project", "T")
	g, _ := loadGlobal()
	g.login().Project = "GONE"
	if err := saveGlobal(g); err != nil {
		t.Fatal(err)
	}
	_, errOut, err := run(authCmd(), tok, "login", "--token-stdin", "--url", srvURL)
	if err != nil || !strings.Contains(errOut, "saved default project GONE is gone") || project() != "" {
		t.Fatalf("stale project: %q %v %q", errOut, err, project())
	}
}

// In a terminal the project prompt offers the saved project as its default.
func TestChooseProject(t *testing.T) {
	ps := []projectInfo{{Prefix: "T", Name: "Main"}, {Prefix: "OPS", Name: "OPS"}}
	for _, c := range []struct {
		name, in, flag, saved, want string
		flagSet                     bool
	}{
		{name: "enter keeps saved", in: "\n", saved: "OPS", want: "OPS"},
		{name: "typed wins", in: "t\n", saved: "OPS", want: "T"},
		{name: "no saved, blank is none", in: "\n", want: ""},
		{name: "flag clears without asking", in: "t\n", saved: "OPS", flagSet: true, want: ""},
		{name: "gone saved isn't offered", in: "\n", saved: "GONE", want: ""},
	} {
		var errOut bytes.Buffer
		p := &prompter{br: bufio.NewReader(strings.NewReader(c.in)), out: &errOut}
		got, err := chooseProject(p, ps, c.flag, c.flagSet, true, c.saved)
		if err != nil || got != c.want {
			t.Errorf("%s: %q %v", c.name, got, err)
		}
		offered := strings.Contains(errOut.String(), "["+c.saved+"]")
		if want := c.saved == "OPS" && !c.flagSet; c.saved != "" && offered != want {
			t.Errorf("%s: prompt offered the saved project %v, want %v: %q", c.name, offered, want, errOut.String())
		}
	}
}

// The original {url, token} file becomes the default login, rewritten in
// the new shape.
func TestConfigMigrates(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	path, _ := configPath()
	os.MkdirAll(filepath.Dir(path), 0o700)
	if err := os.WriteFile(path, []byte(`{"url":"https://cutie.example","token":"cutie_abc"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := loadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if l := g.login(); l == nil || l.URL != "https://cutie.example" || l.Token != "cutie_abc" {
		t.Fatalf("login: %+v", l)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), `"version": 2`) || !strings.Contains(string(b), `"logins"`) || strings.HasPrefix(string(b), `{"url"`) {
		t.Fatalf("not rewritten: %s", b)
	}
}

// syncBuffer is a bytes.Buffer safe to read while a command writes it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// withOIDC configures OIDC sign-in, which device login needs. The
// provider is never contacted: the device flow doesn't use it.
func withOIDC(s *api.Server) {
	s.OIDC = &api.OIDCConfig{Issuer: "http://127.0.0.1:1", ClientID: "qt", ClientSecret: "s"}
}

// rootSSO is a hostedEnv option: it invites root and signs them in as an
// OIDC sign-in would, storing the session id in *sess. Only such a
// browser approves a device sign-in (T-169).
func rootSSO(t *testing.T, sess *string) func(*api.Server) {
	return func(s *api.Server) {
		w, err := s.Svc.Ctl.Workspace("acme")
		if err != nil {
			t.Fatal(err)
		}
		id, err := s.Svc.Ctl.CreateIdentity(control.ServerAdmin, w.ID, "root@example.com", "root", model.ScopeAdmin)
		if err != nil {
			t.Fatal(err)
		}
		if *sess, _, err = s.Svc.Ctl.SessionFromIdentity(id.ID); err != nil {
			t.Fatal(err)
		}
	}
}

// qt auth login with no token signs in through the browser: it prints a
// link and code, and once someone signed in to the web UI approves the
// code, saves a token of its own.
func TestAuthLoginDevice(t *testing.T) {
	var sess string
	srvURL, tok := hostedEnv(t, withOIDC, rootSSO(t, &sess))
	defer func(d time.Duration) { control.DevicePollInterval = d }(control.DevicePollInterval)
	control.DevicePollInterval = time.Second
	opened := ""
	defer func(f func(string) error) { openBrowser = f }(openBrowser)
	openBrowser = func(u string) error { opened = u; return nil }

	cmd := authCmd()
	var stdout bytes.Buffer
	var stderr syncBuffer
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"login", "--url", srvURL})
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	done := make(chan error, 1)
	go func() { done <- cmd.Execute() }()

	approveDevice(t, srvURL, sess, &stderr, &opened)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("login: %v\n%s", err, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("login still waiting: %s", stderr.String())
	}
	if out := stdout.String(); !strings.HasPrefix(out, "Logged in to "+srvURL+" as root (workspace ws_") || !strings.HasSuffix(out, "scope write)\n") {
		t.Fatalf("login output: %q", out)
	}
	g, err := loadGlobal()
	if err != nil || g.login() == nil || g.login().Token == tok || !strings.HasPrefix(g.login().Token, "cutie_") {
		t.Fatalf("saved login: %+v %v", g.login(), err)
	}
	// The saved token is the device's own: listed by name, revocable.
	var ts struct {
		Tokens []control.TokenInfo `json:"tokens"`
	}
	if err := client.New(srvURL, tok).Do(context.Background(), "GET", "/v1/tokens", nil, &ts); err != nil || len(ts.Tokens) != 1 || ts.Tokens[0].Name != deviceName()+" qt-cli" {
		t.Fatalf("tokens: %+v %v", ts, err)
	}
	if err := client.New(srvURL, tok).Do(context.Background(), "DELETE", "/v1/tokens/"+ts.Tokens[0].ID, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(authCmd(), "", "status"); err == nil || !strings.Contains(err.Error(), "unauthorized") {
		t.Fatalf("status after revoking the device token: %v", err)
	}
}

// approveDevice waits for the device link and code on stderr, checks the
// browser was opened at it, and approves the code in the web UI as the
// browser session sess (rootSSO).
func approveDevice(t *testing.T, srvURL, sess string, stderr *syncBuffer, opened *string) {
	t.Helper()
	// The person opens the link, signed in, and approves the code.
	// (Waiting... comes after the browser is opened.)
	code := regexp.MustCompile(`Open (\S+)/device and enter ([A-Z]{4}-[A-Z]{4})\n(?:.*\n)?Waiting for approval`)
	var m []string
	for deadline := time.Now().Add(5 * time.Second); m == nil; {
		if time.Now().After(deadline) {
			t.Fatalf("no code printed: %q", stderr.String())
		}
		time.Sleep(10 * time.Millisecond)
		m = code.FindStringSubmatch(stderr.String())
	}
	if m[1] != srvURL || *opened != srvURL+"/device?code="+m[2] {
		t.Fatalf("link %q, opened %q", m[1], *opened)
	}
	browser := client.New(srvURL, "")
	same := client.Req{Headers: map[string]string{"Sec-Fetch-Site": "same-origin"}}
	browser.Header = http.Header{"Cookie": {api.SessionCookie + "=" + sess}}
	if err := browser.Do(context.Background(), "POST", "/v1/auth/device/"+m[2]+"/approve", map[string]string{}, nil, same); err != nil {
		t.Fatal(err)
	}
}

// The CLI opens only http(s) links on the server it signs in to.
func TestOnServer(t *testing.T) {
	for link, want := range map[string]bool{
		"https://cutie.example/device?code=BCDF-GHJK": true,
		"http://cutie.example/device":                 true, // behind a TLS proxy the scheme can differ
		"https://evil.example/device":                 false,
		"file:///usr/bin/xterm":                       false,
		"javascript:alert(1)":                         false,
	} {
		if got := onServer(link, "https://cutie.example"); got != want {
			t.Errorf("%s: %v, want %v", link, got, want)
		}
	}
}

// A server that stops answering mid-wait (a restart, a deploy) doesn't end
// the sign-in: the CLI keeps polling until the code expires.
func TestDeviceLoginRidesOutOutage(t *testing.T) {
	var polls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/auth/device" {
			w.Write([]byte(`{"device_code":"cd_x","user_code":"BCDF-GHJK","verification_uri":"x","verification_uri_complete":"x","interval":0,"expires_in":30}`))
			return
		}
		switch polls++; polls {
		case 1: // an ingress with no backend
			http.Error(w, "upstream unavailable", http.StatusServiceUnavailable)
		case 2: // the server dies mid-request
			c, _, _ := w.(http.Hijacker).Hijack()
			c.Close()
		default:
			w.Write([]byte(`{"token":"cutie_device"}`))
		}
	}))
	defer srv.Close()
	var out bytes.Buffer
	tok, err := deviceLogin(context.Background(), &out, srv.URL, "qt-cli", false)
	if err != nil || tok != "cutie_device" || polls != 3 || strings.Count(out.String(), "isn't answering") != 1 {
		t.Fatalf("token %q, err %v, polls %d, output %q", tok, err, polls, out.String())
	}
}

// Without OIDC there is no browser sign-in: with no terminal to paste a
// token into, login says to pass one; --device fails the same way.
func TestAuthLoginNoDeviceSignIn(t *testing.T) {
	srvURL, tok := hostedEnv(t)
	for _, args := range [][]string{{"login", "--url", srvURL}, {"login", "--url", srvURL, "--device"}} {
		if _, _, err := run(authCmd(), "", args...); !errors.Is(err, errNoDeviceLogin) {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if _, _, err := run(authCmd(), tok, "login", "--url", srvURL, "--token-stdin", "--device"); err == nil || !strings.Contains(err.Error(), "none of the others") {
		t.Fatalf("--device with --token-stdin: %v", err)
	}
}

func TestNormalizeURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://cutie.example.com":           "https://cutie.example.com",
		"https://cutie.example.com/":          "https://cutie.example.com",
		"https://cutie.example.com/board":     "https://cutie.example.com",
		"https://cutie.example.com/board/":    "https://cutie.example.com",
		"https://cutie.example.com/mcp?x=1#f": "https://cutie.example.com",
		"http://localhost:8080/board":         "http://localhost:8080",
		"  https://cutie.example.com/  ":      "https://cutie.example.com",
	} {
		if got, err := normalizeURL(in); err != nil || got != want {
			t.Errorf("normalizeURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"cutie.example.com", "ftp://cutie.example.com", "https://", ""} {
		if got, err := normalizeURL(in); err == nil {
			t.Errorf("normalizeURL(%q) = %q; want an error", in, got)
		}
	}
}
