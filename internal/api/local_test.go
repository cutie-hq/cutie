package api_test

import (
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/tenant"
)

// newLocalEnv is a local daemon's server: one cutie.db, no control database,
// served through LocalHandler. Tokens in e.do are ignored there.
func newLocalEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	db := filepath.Join(dir, "cutie.db")
	reg, err := tenant.NewRegistry(dir, tenant.Options{Path: func(id string) string {
		if id == "local" {
			return db
		}
		return ""
	}})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, reg: reg, ws: "local", svc: &api.Service{Reg: reg}}
	e.srv = httptest.NewServer((&api.Server{Svc: e.svc}).LocalHandler("local", "owner"))
	t.Cleanup(func() { e.srv.Close(); reg.Close() })
	return e
}

// On the socket the actor is X-Cutie-As (else the daemon's fallback), with
// admin scope; it holds leases and writes events under that name.
func TestLocalActor(t *testing.T) {
	e := newLocalEnv(t)
	if r := e.do("", "POST", "/v1/projects", map[string]string{"prefix": "T", "name": "Main"}, "X-Cutie-As", "brendan"); r.code != 201 {
		t.Fatalf("create project: %d %s", r.code, r.raw)
	}
	if r := e.do("", "POST", "/v1/tickets", map[string]string{"title": "a"}); r.code != 201 {
		t.Fatalf("create: %d %s", r.code, r.raw)
	}
	r := e.do("", "POST", "/v1/claim", map[string]string{}, "X-Cutie-As", "impl-7")
	lease, _ := r.body["ticket"].(map[string]any)["lease"].(map[string]any)
	if r.code != 200 || lease["holder"] != "impl-7" {
		t.Fatalf("claim: %d %s", r.code, r.raw)
	}
	if r := e.do("", "GET", "/v1/me", nil); r.code != 200 || r.body["principal"] != "owner" || r.body["workspace"] != "local" || r.body["scope"] != "admin" || r.body["local"] != true {
		t.Fatalf("me (fallback): %d %s", r.code, r.raw)
	}
	if r := e.do("", "GET", "/v1/me", nil, "X-Cutie-As", "Not Valid"); r.code != 400 || r.errCode() != "invalid" {
		t.Fatalf("bad name: %d %s", r.code, r.raw)
	}
	// The board view works without a control database.
	if r := e.do("", "GET", "/v1/snapshot", nil); r.code != 200 || r.body["workspace_name"] != "local" {
		t.Fatalf("snapshot: %d %s", r.code, r.raw)
	}
	// Tokens and sessions belong to `qt serve`: a clear refusal, not a crash.
	if r := e.do("", "GET", "/v1/tokens", nil); r.code != 400 || r.errCode() != "invalid" {
		t.Fatalf("tokens: %d %s", r.code, r.raw)
	}
	if r := e.do("", "POST", "/v1/session", map[string]string{"token": "cutie_x"}, "Sec-Fetch-Site", "same-origin"); r.code != 400 || r.errCode() != "invalid" {
		t.Fatalf("session: %d %s", r.code, r.raw)
	}
}

// X-Cutie-As means nothing to the TCP server's Handler(): without a token the
// request is unauthorized, whatever name it claims.
func TestAsHeaderIgnoredOverTCP(t *testing.T) {
	e := newEnv(t)
	if r := e.do("", "GET", "/v1/me", nil, "X-Cutie-As", "root"); r.code != 401 || r.errCode() != "unauthorized" {
		t.Fatalf("want 401, got %d %s", r.code, r.raw)
	}
	if r := e.do(e.agent, "GET", "/v1/me", nil, "X-Cutie-As", "root"); r.code != 200 || r.body["principal"] != "agent-1" {
		t.Fatalf("token wins: %d %s", r.code, r.raw)
	}
}
