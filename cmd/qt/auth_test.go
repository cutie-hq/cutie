package main

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/brendanstennett/quick-ticket/internal/api"
	"github.com/brendanstennett/quick-ticket/internal/control"
	"github.com/brendanstennett/quick-ticket/internal/engine"
	"github.com/brendanstennett/quick-ticket/internal/mcp"
	"github.com/brendanstennett/quick-ticket/internal/model"
	"github.com/brendanstennett/quick-ticket/internal/tenant"
)

// hostedEnv is a server (API and MCP) with projects T and OPS and an admin
// token for root; the user config lives in a temp dir.
func hostedEnv(t *testing.T) (srvURL, tok string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("QT_URL", "")
	t.Setenv("QT_TOKEN", "")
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
	srv := httptest.NewServer((&api.Server{Svc: svc, MCP: mcp.Handler(svc, nil)}).Handler())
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
	if _, _, err := run(authCmd(), "qt_bogus", "login", "--url", srvURL, "--token-stdin"); err == nil || !strings.Contains(err.Error(), "unauthorized") {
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
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("config mode: %v %v", fi, err)
	}
	out, _, err = run(authCmd(), "", "status")
	if err != nil || !strings.Contains(out, "principal  root") || !strings.Contains(out, "project    OPS") ||
		!strings.Contains(out, "token      "+maskToken(tok)) || strings.Contains(out, tok) {
		t.Fatalf("get: %q %v", out, err)
	}
	if out, _, err = run(authCmd(), "", "logout"); err != nil || !strings.Contains(out, "Logged out of "+srvURL) {
		t.Fatalf("logout: %q %v", out, err)
	}
	if _, _, err := run(authCmd(), "", "status"); err != errNotLoggedIn {
		t.Fatalf("after logout: %v", err)
	}
}

// The original {url, token} file becomes the default login, rewritten in
// the new shape.
func TestConfigMigrates(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	path, _ := configPath()
	os.MkdirAll(filepath.Dir(path), 0o700)
	if err := os.WriteFile(path, []byte(`{"url":"https://qt.example","token":"qt_abc"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := loadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if l := g.login(); l == nil || l.URL != "https://qt.example" || l.Token != "qt_abc" {
		t.Fatalf("login: %+v", l)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), `"version": 2`) || !strings.Contains(string(b), `"logins"`) || strings.HasPrefix(string(b), `{"url"`) {
		t.Fatalf("not rewritten: %s", b)
	}
}

func TestMaskToken(t *testing.T) {
	for in, want := range map[string]string{
		"qt_abcdefghijklmnopqrstuvwxyz": "qt_abcd…wxyz",
		"qt_short":                      "qt_…",
		"nope":                          "…",
	} {
		if got := maskToken(in); got != want {
			t.Errorf("maskToken(%q) = %q, want %q", in, got, want)
		}
	}
}
