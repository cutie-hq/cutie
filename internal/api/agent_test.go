package api_test

import (
	"strings"
	"testing"

	"github.com/cutie-hq/cutie/internal/model"
)

// A lease's agent is the name of the token that claimed it (T-190): a token
// a person mints for an agent names that agent; their unnamed token and
// their browser session leave it out (the person is the agent).
func TestLeaseAgentIsTokenName(t *testing.T) {
	e := newEnv(t)
	sess := e.sso("agent-1", model.ScopeWrite)
	r := e.cookieDo(sess, "POST", "/v1/tokens", `{"scope":"write","name":"fizz"}`, sameSite...)
	if r.code != 201 {
		t.Fatalf("mint: %d %s", r.code, r.raw)
	}
	fizz := r.body["token"].(string)
	for range 3 {
		if r := e.do(e.admin, "POST", "/v1/tickets", `{"title":"t"}`); r.code != 201 {
			t.Fatalf("create: %d %s", r.code, r.raw)
		}
	}
	claim := func(r resp) {
		t.Helper()
		if r.code != 200 {
			t.Fatalf("claim: %d %s", r.code, r.raw)
		}
	}
	claim(e.do(fizz, "POST", "/v1/tickets/claim", `{"ids":["T-1"]}`))
	claim(e.do(e.agent, "POST", "/v1/tickets/claim", `{"ids":["T-2"]}`))
	claim(e.cookieDo(sess, "POST", "/v1/tickets/claim", `{"ids":["T-3"]}`, sameSite...))

	if l, _ := e.do(e.read, "GET", "/v1/tickets/T-1?fields=lease", nil).body["lease"].(map[string]any); l["holder"] != "agent-1" || l["agent"] != "fizz" {
		t.Fatalf("T-1 lease = %v", l)
	}
	want := map[string]any{"T-1": "fizz", "T-2": nil, "T-3": nil}
	snap := e.do(e.read, "GET", "/v1/snapshot", nil)
	// Each identity got an avatar on its first lease (T-191): agent-1's
	// unnamed token and its session are one identity, fizz another.
	ag, _ := snap.body["agents"].([]any)
	if len(ag) != 2 {
		t.Fatalf("snapshot agents = %v", snap.body["agents"])
	}
	a0, a1 := ag[0].(map[string]any), ag[1].(map[string]any)
	if a0["principal"] != "agent-1" || a0["agent"] != nil || a1["principal"] != "agent-1" || a1["agent"] != "fizz" || a0["avatar"] == a1["avatar"] {
		t.Fatalf("snapshot agents = %v", ag)
	}
	if r := e.do(e.read, "GET", "/v1/changes?since=0", nil); strings.Count(r.raw, `"type":"agent.added"`) != 2 {
		t.Fatalf("agent.added events: %s", r.raw)
	}
	for _, tk := range snap.body["tickets"].([]any) {
		tk := tk.(map[string]any)
		l, _ := tk["lease"].(map[string]any)
		if l == nil || l["holder"] != "agent-1" || l["agent"] != want[tk["id"].(string)] {
			t.Fatalf("%s snapshot lease = %v, want agent %v", tk["id"], l, want[tk["id"].(string)])
		}
	}
}

// A desk's score (T-203): the snapshot's agents carry passed_today, the
// passed outcome comments each identity posted since day_start (default
// the UTC day). comment.added carries the token's name as agent; it is
// never a request field, and comment reads leave it out.
func TestDeskScoreSnapshot(t *testing.T) {
	e := newEnv(t)
	sess := e.sso("agent-1", model.ScopeWrite)
	r := e.cookieDo(sess, "POST", "/v1/tokens", `{"scope":"write","name":"fizz"}`, sameSite...)
	if r.code != 201 {
		t.Fatalf("mint: %d %s", r.code, r.raw)
	}
	fizz := r.body["token"].(string)
	if r := e.do(e.admin, "POST", "/v1/tickets", `{"title":"t"}`); r.code != 201 {
		t.Fatalf("create: %d %s", r.code, r.raw)
	}
	if r := e.do(fizz, "POST", "/v1/tickets/claim", `{"ids":["T-1"]}`); r.code != 200 {
		t.Fatalf("claim: %d %s", r.code, r.raw)
	}
	for _, body := range []string{`{"body":"done","outcome":"passed"}`, `{"body":"oops","outcome":"failed"}`, `{"body":"note"}`} {
		if r := e.do(fizz, "POST", "/v1/tickets/T-1/comments", body); r.code != 201 {
			t.Fatalf("comment: %d %s", r.code, r.raw)
		}
	}
	if r := e.do(fizz, "POST", "/v1/tickets/T-1/comments", `{"body":"x","agent":"someone"}`); r.code != 400 {
		t.Fatalf("a request-supplied agent: %d %s", r.code, r.raw)
	}
	score := func(q string) any {
		t.Helper()
		r := e.do(e.read, "GET", "/v1/snapshot"+q, nil)
		if r.code != 200 {
			t.Fatalf("snapshot%s: %d %s", q, r.code, r.raw)
		}
		ag := r.body["agents"].([]any)
		if len(ag) != 1 || ag[0].(map[string]any)["agent"] != "fizz" {
			t.Fatalf("agents = %v", ag)
		}
		return ag[0].(map[string]any)["passed_today"]
	}
	if got := score(""); got != 1.0 {
		t.Fatalf("passed_today = %v, want 1", got)
	}
	if got := score("?day_start=2000-01-01T00:00:00-05:00"); got != 1.0 {
		t.Fatalf("passed_today since 2000 = %v, want 1", got)
	}
	if got := score("?day_start=2999-01-01T00:00:00Z"); got != nil {
		t.Fatalf("passed_today from the future = %v, want absent", got)
	}
	if r := e.do(e.read, "GET", "/v1/snapshot?day_start=today", nil); r.code != 400 || !strings.Contains(r.raw, `"invalid"`) {
		t.Fatalf("bad day_start: %d %s", r.code, r.raw)
	}
	if r := e.do(e.read, "GET", "/v1/changes?since=0&types=comment.added", nil); strings.Count(r.raw, `"agent":"fizz"`) != 3 {
		t.Fatalf("comment.added agents: %s", r.raw)
	}
	if r := e.do(e.read, "GET", "/v1/tickets/T-1/comments", nil); strings.Contains(r.raw, "fizz") {
		t.Fatalf("comment reads show the agent: %s", r.raw)
	}
}
