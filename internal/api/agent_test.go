package api_test

import (
	"fmt"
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

// A desk's score (T-203): GET /v1/agents/passed lists each identity's
// passed outcome comments, all time, as [ticket n, comment id] pairs, and
// the seq they are current at; an identity with none is left out, and the
// snapshot carries none. comment.added carries the token's
// name as agent; it is never a request field, and comment reads leave it out.
func TestDeskScoreSnapshot(t *testing.T) {
	e := newEnv(t)
	sess := e.sso("agent-1", model.ScopeWrite)
	mint := func(name string) string {
		t.Helper()
		r := e.cookieDo(sess, "POST", "/v1/tokens", `{"scope":"write","name":"`+name+`"}`, sameSite...)
		if r.code != 201 {
			t.Fatalf("mint: %d %s", r.code, r.raw)
		}
		return r.body["token"].(string)
	}
	fizz, buzz := mint("fizz"), mint("buzz")
	// OPS-1 takes the server's n 1, so T-1 is n 2: the pairs' n is not the
	// id's number, and ids maps one to the other.
	addProject(t, e.svc, e.ws, "OPS")
	e.newTicket(e.admin, map[string]any{"title": "ops", "project": "OPS"})
	for range 2 {
		if r := e.do(e.admin, "POST", "/v1/tickets", `{"title":"t","project":"T"}`); r.code != 201 {
			t.Fatalf("create: %d %s", r.code, r.raw)
		}
	}
	for tok, id := range map[string]string{fizz: "T-1", buzz: "T-2"} {
		if r := e.do(tok, "POST", "/v1/tickets/claim", `{"ids":["`+id+`"]}`); r.code != 200 {
			t.Fatalf("claim: %d %s", r.code, r.raw)
		}
	}
	var passed any
	for _, body := range []string{`{"body":"done","outcome":"passed"}`, `{"body":"oops","outcome":"failed"}`, `{"body":"note"}`} {
		r := e.do(fizz, "POST", "/v1/tickets/T-1/comments", body)
		if r.code != 201 {
			t.Fatalf("comment: %d %s", r.code, r.raw)
		}
		if passed == nil {
			passed = r.body["comment"]
		}
	}
	if r := e.do(buzz, "POST", "/v1/tickets/T-2/comments", `{"body":"oops","outcome":"failed"}`); r.code != 201 {
		t.Fatalf("comment: %d %s", r.code, r.raw)
	}
	if r := e.do(fizz, "POST", "/v1/tickets/T-1/comments", `{"body":"x","agent":"someone"}`); r.code != 400 {
		t.Fatalf("a request-supplied agent: %d %s", r.code, r.raw)
	}
	r := e.do(e.read, "GET", "/v1/agents/passed", nil)
	if r.code != 200 {
		t.Fatalf("agents/passed: %d %s", r.code, r.raw)
	}
	got := map[string]any{}
	for _, a := range r.body["agents"].([]any) {
		a := a.(map[string]any)
		got[a["agent"].(string)] = a["passed"]
	}
	if len(got) != 1 || fmt.Sprint(got["fizz"]) != fmt.Sprint([]any{[]any{2.0, passed}}) {
		t.Fatalf("agents' passed = %v, want fizz [[2 %v]] and none for buzz", got, passed)
	}
	// n is the server's number; ids names it, since events carry only ids.
	if ids, _ := r.body["ids"].(map[string]any); len(ids) != 1 || ids["2"] != "T-1" {
		t.Fatalf("ids = %v, want {2: T-1}", r.body["ids"])
	}
	// Current at the last event: the comments' seq.
	if s := e.do(e.read, "GET", "/v1/snapshot", nil); r.body["seq"] != s.body["seq"] || strings.Contains(s.raw, `"passed"`) {
		t.Fatalf("agents/passed seq %v, snapshot seq %v; the snapshot carries no pairs: %s", r.body["seq"], s.body["seq"], s.raw)
	}
	if r := e.do(e.read, "GET", "/v1/changes?since=0&types=comment.added", nil); strings.Count(r.raw, `"agent":"fizz"`) != 3 {
		t.Fatalf("comment.added agents: %s", r.raw)
	}
	if r := e.do(e.read, "GET", "/v1/tickets/T-1/comments", nil); strings.Contains(r.raw, "fizz") {
		t.Fatalf("comment reads show the agent: %s", r.raw)
	}
}
