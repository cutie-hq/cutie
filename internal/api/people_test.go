package api_test

import (
	"path/filepath"
	"strings"
	"testing"
)

// People on tickets over HTTP (T-128): a token-only server needs no OIDC.
// root (the admin token's principal) is a member, reports what it creates,
// is assignable, and is what me means for it.
func TestPeopleTokenOnly(t *testing.T) {
	e := newEnv(t)
	id := e.newTicket(e.admin, map[string]any{"title": "a", "assignee": "root"})
	r := e.do(e.read, "GET", "/v1/tickets/"+id+"?fields=%2Breporter", nil)
	if r.body["reporter"] != "root" || r.body["assignee"] != "root" {
		t.Fatalf("get +reporter: %s", r.raw)
	}
	if r := e.do(e.read, "GET", "/v1/tickets/"+id, nil); strings.Contains(r.raw, "reporter") {
		t.Fatalf("reporter in the default view: %s", r.raw)
	}
	// me in an update, and in query filters.
	if r := e.do(e.agent, "PATCH", "/v1/tickets/"+id, map[string]any{"assignee": "me"}); r.code != 200 {
		t.Fatalf("assign me: %d %s", r.code, r.raw)
	}
	if e.assignee(id) != "agent-1" {
		t.Fatalf("assignee = %q", e.assignee(id))
	}
	for path, tok := range map[string]string{"/v1/tickets?assignee=me": e.agent, "/v1/tickets?reporter=me": e.admin} {
		r := e.do(tok, "GET", path, nil)
		items, _ := r.body["items"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["id"] != id {
			t.Fatalf("%s: %s", path, r.raw)
		}
	}
	if r := e.do(e.agent, "GET", "/v1/tickets?reporter=me", nil); !strings.Contains(r.raw, `"items":[]`) {
		t.Fatalf("reporter=me as agent-1: %s", r.raw)
	}
	// The snapshot carries the reporter.
	if r := e.do(e.read, "GET", "/v1/snapshot", nil); !strings.Contains(r.raw, `"reporter":"root"`) {
		t.Fatalf("snapshot lacks reporter: %s", r.raw)
	}
	// A typo is refused with a near match and the server's add route.
	r = e.do(e.agent, "PATCH", "/v1/tickets/"+id, map[string]any{"assignee": "rooot"})
	if r.code != 422 || r.errCode() != "unknown_assignee" || !strings.Contains(r.raw, "did you mean root?") || !strings.Contains(r.raw, "POST /v1/members") {
		t.Fatalf("typo: %d %s", r.code, r.raw)
	}
	// Unassigning is always allowed.
	if r := e.do(e.agent, "PATCH", "/v1/tickets/"+id, map[string]any{"assignee": ""}); r.code != 200 || e.assignee(id) != "" {
		t.Fatalf("unassign: %d %s", r.code, r.raw)
	}
}

// On a local board me is the X-Cutie-As actor, and the refusal's hint names
// `qt member add`.
func TestPeopleLocalBoard(t *testing.T) {
	e := newLocalEnvAt(t, filepath.Join(t.TempDir(), "cutie.db"))
	as := func(name string) []string { return []string{"X-Cutie-As", name} }
	if r := e.do("", "POST", "/v1/projects", map[string]string{"prefix": "T", "name": "Main"}, as("brendan")...); r.code != 201 {
		t.Fatalf("project: %d %s", r.code, r.raw)
	}
	r := e.do("", "POST", "/v1/tickets", map[string]any{"title": "a", "assignee": "me"}, as("brendan")...)
	if r.code != 201 {
		t.Fatalf("create: %d %s", r.code, r.raw)
	}
	id := r.body["id"].(string)
	if r := e.do("", "GET", "/v1/tickets/"+id+"?fields=%2Breporter", nil); r.body["assignee"] != "brendan" || r.body["reporter"] != "brendan" {
		t.Fatalf("get: %s", r.raw)
	}
	r = e.do("", "PATCH", "/v1/tickets/"+id, map[string]any{"assignee": "maya"}, as("brendan")...)
	if r.code != 422 || !strings.Contains(r.raw, "`qt member add maya` declares a teammate") {
		t.Fatalf("non-member: %d %s", r.code, r.raw)
	}
}
