package api_test

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/cutie-hq/cutie/internal/engine"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/blob"
	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/model"
	"github.com/cutie-hq/cutie/internal/store"
	"github.com/cutie-hq/cutie/internal/tenant"
)

type env struct {
	t     testing.TB
	svc   *api.Service
	srv   *httptest.Server
	admin string
	agent string
	read  string
	reg   *tenant.Registry
	ws    string
	dir   string // data dir: system.db, blobs/
	// insecure is the same service behind a server that allows insecure
	// token minting (insecureDo).
	insecure    *httptest.Server
	viaInsecure bool
}

// newEnv is a workspace with one project, T.
func newEnv(t testing.TB) *env {
	t.Helper()
	e := newBareEnv(t)
	addProject(t, e.svc, e.ws, "T")
	return e
}

// newBareEnv is a workspace as created: no projects.
func newBareEnv(t testing.TB) *env {
	t.Helper()
	dir := t.TempDir()
	ctl, err := control.Open(filepath.Join(dir, "system.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc := &api.Service{Ctl: ctl}
	reg, err := tenant.NewRegistry(dir, tenant.Options{OnLoad: svc.ReconcileMembers})
	if err != nil {
		t.Fatal(err)
	}
	w, err := ctl.CreateWorkspace("acme")
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, reg: reg, ws: w.ID, dir: dir}
	e.admin, _, _ = ctl.CreateToken(w.ID, "root", model.ScopeAdmin)
	e.agent, _, _ = ctl.CreateToken(w.ID, "agent-1", model.ScopeWrite)
	e.read, _, _ = ctl.CreateToken(w.ID, "viewer", model.ScopeRead)
	blobs, err := blob.NewFS(filepath.Join(dir, "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	svc.Reg, svc.Blobs = reg, blobs
	e.svc = svc
	s := &api.Server{Svc: e.svc}
	e.srv = httptest.NewServer(s.Handler())
	t.Cleanup(func() { e.srv.Close(); reg.Close(); ctl.Close() })
	return e
}

type resp struct {
	code   int
	body   map[string]any
	raw    string
	header http.Header
}

func (e *env) do(tok, method, path string, body any, hdr ...string) resp {
	e.t.Helper()
	r, err := e.doErr(tok, method, path, body, hdr...)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

// doErr is do without the test dependency: a transport failure is returned,
// not Fatal'd, so a goroutine spawned by a test can hand the error back to
// the test goroutine — t.Fatal is only safe there (T-156).
func (e *env) doErr(tok, method, path string, body any, hdr ...string) (resp, error) {
	var rd io.Reader
	if body != nil {
		switch b := body.(type) {
		case string:
			rd = strings.NewReader(b)
		default:
			buf, _ := json.Marshal(b)
			rd = bytes.NewReader(buf)
		}
	}
	base := e.srv.URL
	if e.viaInsecure {
		base = e.insecureServer().URL
	}
	req, _ := http.NewRequest(method, base+path, rd)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Add(hdr[i], hdr[i+1]) // a repeated name sends each line
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return resp{}, err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	r := resp{code: res.StatusCode, raw: string(raw), header: res.Header}
	_ = json.Unmarshal(raw, &r.body)
	return r, nil
}

// insecureServer is e.svc behind a server with insecure token minting on
// (qt serve --insecure-token-minting), started on first use.
func (e *env) insecureServer() *httptest.Server {
	if e.insecure == nil {
		e.insecure = httptest.NewServer((&api.Server{Svc: e.svc, InsecureTokenMinting: true}).Handler())
		e.t.Cleanup(e.insecure.Close)
	}
	return e.insecure
}

// insecureDo is do against insecureServer: how tests about something other
// than who may mint still mint over HTTP with a token.
func (e *env) insecureDo(tok, method, path string, body any, hdr ...string) resp {
	e.t.Helper()
	e.viaInsecure = true
	defer func() { e.viaInsecure = false }()
	return e.do(tok, method, path, body, hdr...)
}

// withInsecureMinting makes e's own server allow insecure token minting.
func (e *env) withInsecureMinting() *env {
	e.srv.Close()
	e.srv = httptest.NewServer((&api.Server{Svc: e.svc, InsecureTokenMinting: true}).Handler())
	return e
}

// sso signs principal in through OIDC, as an invited person of scope, and
// returns the session id the cookie carries (control.SessionFromIdentity:
// the session an OIDC sign-in makes, without the provider round trip).
func (e *env) sso(principal string, scope model.Scope) string {
	e.t.Helper()
	id, err := e.svc.Ctl.CreateIdentity(control.ServerAdmin, e.ws, principal+"@example.com", principal, scope)
	if err != nil {
		e.t.Fatal(err)
	}
	sess, _, err := e.svc.Ctl.SessionFromIdentity(id.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return sess
}

func (r resp) errCode() string {
	if e, ok := r.body["error"].(map[string]any); ok {
		return e["code"].(string)
	}
	return ""
}

func TestHTTPFlow(t *testing.T) {
	e := newEnv(t)

	if r := e.do("", "GET", "/v1/me", nil); r.code != 401 {
		t.Fatalf("no token: %d", r.code)
	}
	if r := e.do("cutie_nope", "GET", "/v1/me", nil); r.code != 401 {
		t.Fatalf("bad token: %d", r.code)
	}
	if r := e.do(e.read, "POST", "/v1/tickets", map[string]any{"title": "x"}); r.code != 403 {
		t.Fatalf("read token wrote: %d %s", r.code, r.raw)
	}

	// Batch plan with refs.
	r := e.do(e.agent, "POST", "/v1/batch", `{"ops":[
		{"op":"create","ref":"$e","title":"Epic"},
		{"op":"create","ref":"$a","parent":"$e","title":"A","labels":["area:auth"],"body":"do a"},
		{"op":"create","ref":"$b","parent":"$e","title":"B","depends_on":["$a"]}]}`)
	if r.code != 200 || r.body["refs"].(map[string]any)["$b"] != "T-3" {
		t.Fatalf("batch: %d %s", r.code, r.raw)
	}
	// Strict decoding catches typos.
	r = e.do(e.agent, "POST", "/v1/batch", `{"ops":[{"op":"create","title":"x","depends":["T-1"]}]}`)
	if r.code != 400 || !strings.Contains(r.raw, "depends") {
		t.Fatalf("typo accepted: %d %s", r.code, r.raw)
	}
	r = e.do(e.agent, "POST", "/v1/tickets", `{"title":"x","prio":1}`)
	if r.code != 400 {
		t.Fatalf("typo accepted: %d %s", r.code, r.raw)
	}

	// Terse default read.
	r = e.do(e.agent, "GET", "/v1/tickets/T-2", nil)
	if r.code != 200 || r.body["body"] != nil || r.body["ready"] != true || r.header.Get("ETag") != "1" {
		t.Fatalf("get: %d %s", r.code, r.raw)
	}
	if len(r.raw) > 200 {
		t.Fatalf("default read is %d bytes: %s", len(r.raw), r.raw)
	}

	// Claim skips the epic (container) and the blocked ticket.
	r = e.do(e.agent, "POST", "/v1/claim", `{"ttl":"10m"}`)
	tk := r.body["ticket"].(map[string]any)
	if tk["id"] != "T-2" || tk["body"] != "do a" {
		t.Fatalf("claim: %s", r.raw)
	}
	r = e.do(e.admin, "POST", "/v1/claim", nil)
	if r.code != 200 || r.body["ticket"] != nil {
		t.Fatalf("second claim should find nothing: %s", r.raw)
	}
	// Hand-picked ids that can't be claimed explain why, and nothing is leased.
	r = e.do(e.admin, "POST", "/v1/tickets/claim", `{"ids":["T-1","T-2"],"ttl":"10m"}`)
	why, _ := r.body["why"].(map[string]any)
	if r.code != 200 || r.body["tickets"] != nil || why["T-1"] != "has open children" ||
		!strings.HasPrefix(why["T-2"].(string), "leased by ") {
		t.Fatalf("hand-picked claim: %d %s", r.code, r.raw)
	}
	// ids are no longer a claim_next filter.
	if r = e.do(e.admin, "POST", "/v1/claim", `{"ids":["T-2"]}`); r.code != 400 || r.errCode() != model.CodeInvalid {
		t.Fatalf("claim_next with ids: %d %s", r.code, r.raw)
	}
	if r = e.do(e.admin, "POST", "/v1/tickets/claim", `{"ids":[]}`); r.code != 400 || r.errCode() != model.CodeInvalid {
		t.Fatalf("claim with no ids: %d %s", r.code, r.raw)
	}

	// CAS via If-Match.
	r = e.do(e.agent, "PATCH", "/v1/tickets/T-2", `{"title":"A!"}`, "If-Match", "7")
	if r.code != 409 || r.errCode() != model.CodeConflict {
		t.Fatalf("stale If-Match: %d %s", r.code, r.raw)
	}
	r = e.do(e.agent, "PATCH", "/v1/tickets/T-2", `{"title":"A!","add_labels":["type:feat"]}`, "If-Match", "1")
	if r.code != 200 || r.body["version"].(float64) != 2 {
		t.Fatalf("patch: %d %s", r.code, r.raw)
	}
	// A body update is named, not echoed: a few dozen bytes whatever its size.
	big := strings.Repeat("spec ", 400)
	r = e.do(e.agent, "PATCH", "/v1/tickets/T-1", map[string]any{"body": big})
	if r.code != 200 || len(r.raw) > 64 || strings.Contains(r.raw, "spec") ||
		!strings.Contains(r.raw, `"changed":{"body":true}`) {
		t.Fatalf("body patch echoed: %d %d bytes %s", r.code, len(r.raw), r.raw)
	}

	// Long-poll: get cursor, then complete in the background. The goroutine
	// reports transport and HTTP failures over errc and the deferred receive
	// joins it on every exit path, ahead of the cleanup that closes the
	// server — so it can neither outlive the test nor Fatal outside the
	// test goroutine.
	r = e.do(e.agent, "GET", "/v1/changes", nil)
	cursor := int(r.body["cursor"].(float64))
	errc := make(chan error, 1)
	go func() {
		time.Sleep(50 * time.Millisecond)
		r, err := e.doErr(e.agent, "POST", "/v1/tickets/T-2/complete", nil, "Idempotency-Key", "done-2")
		if err == nil && r.code != 200 {
			err = fmt.Errorf("complete: %d %s", r.code, r.raw)
		}
		errc <- err
	}()
	defer func() {
		if err := <-errc; err != nil {
			t.Errorf("background complete: %v", err)
		}
	}()
	r = e.do(e.agent, "GET", "/v1/changes?wait=5s&types=ticket&since="+itoa(cursor), nil)
	evs := r.body["events"].([]any)
	if len(evs) != 1 || evs[0].(map[string]any)["type"] != "ticket.updated" {
		t.Fatalf("changes: %s", r.raw)
	}

	// Idempotent replay.
	r = e.do(e.agent, "POST", "/v1/tickets/T-2/complete", nil, "Idempotency-Key", "done-2")
	if r.header.Get("Idempotent-Replay") != "true" || r.body["unblocked"].([]any)[0] != "T-3" {
		t.Fatalf("replay: %v %s", r.header, r.raw)
	}

	// The same key on a different operation is a new request, not a replay.
	r = e.do(e.agent, "POST", "/v1/tickets/T-3/comments", `{"body":"keyed"}`, "Idempotency-Key", "done-2")
	if r.code != 201 || r.header.Get("Idempotent-Replay") != "" || r.body["comment"] == nil {
		t.Fatalf("key reused across routes replayed: %d %v %s", r.code, r.header, r.raw)
	}

	// Cycle → 409.
	r = e.do(e.agent, "PATCH", "/v1/tickets/T-2", `{"add_depends_on":["T-3"]}`)
	if r.code != 409 || r.errCode() != model.CodeCycle {
		t.Fatalf("cycle: %d %s", r.code, r.raw)
	}

	// Query with labels + FTS.
	r = e.do(e.agent, "GET", "/v1/tickets?label=area:*&q=A&fields=title,labels", nil)
	if r.body["total"].(float64) != 1 {
		t.Fatalf("query: %s", r.raw)
	}
	// fields=id is the id only, as on a single-ticket read.
	r = e.do(e.agent, "GET", "/v1/tickets?label=area:*&q=A&fields=id", nil)
	if it := r.body["items"].([]any); len(it) != 1 || len(it[0].(map[string]any)) != 1 {
		t.Fatalf("query fields=id: %s", r.raw)
	}
	// A word only in a comment finds its ticket.
	r = e.do(e.agent, "GET", "/v1/tickets?q=keyed&fields=id", nil)
	if it := r.body["items"].([]any); len(it) != 1 || it[0].(map[string]any)["id"] != "T-3" {
		t.Fatalf("query comment text: %s", r.raw)
	}

	// Plan.
	r = e.do(e.agent, "GET", "/v1/plan/T-1", nil)
	if r.code != 200 || r.body["open"].(float64) != 1 {
		t.Fatalf("plan: %s", r.raw)
	}

	// Comments.
	e.do(e.agent, "POST", "/v1/tickets/T-3/comments", `{"body":"ready to go"}`)
	r = e.do(e.agent, "GET", "/v1/tickets/T-3?fields=+comments", nil)
	if cs := r.body["comments"].([]any); len(cs) != 2 {
		t.Fatalf("comments: %s", r.raw)
	}
	// "all" includes them on a single-ticket read, never in a list (T-246).
	r = e.do(e.agent, "GET", "/v1/tickets/T-3?fields=all", nil)
	if cs, _ := r.body["comments"].([]any); len(cs) != 2 {
		t.Fatalf("fields=all comments: %s", r.raw)
	}
	r = e.do(e.agent, "GET", "/v1/tickets?fields=all", nil)
	if r.code != 200 || strings.Contains(r.raw, `"comments"`) {
		t.Fatalf("list fields=all: %d %s", r.code, r.raw)
	}

	// History: T-2 was created, claimed, edited, completed.
	r = e.do(e.read, "GET", "/v1/tickets/T-2/history", nil)
	var types []string
	for _, ev := range r.body["events"].([]any) {
		types = append(types, ev.(map[string]any)["type"].(string))
	}
	if strings.Join(types, ",") != "ticket.created,lease.acquired,ticket.updated,ticket.updated,lease.released" {
		t.Fatalf("history types = %v", types)
	}
	r = e.do(e.read, "GET", "/v1/tickets/T-2/history?limit=2", nil)
	if len(r.body["events"].([]any)) != 2 || r.body["next_cursor"] == nil {
		t.Fatalf("history paging: %s", r.raw)
	}
	if r := e.do(e.read, "GET", "/v1/tickets/T-99/history", nil); r.code != 404 {
		t.Fatalf("history of missing ticket: %d", r.code)
	}

	// Stats.
	r = e.do(e.read, "GET", "/v1/stats", nil)
	if r.body["total"].(float64) != 3 || r.body["by_status"].(map[string]any)["done"].(float64) != 1 ||
		r.body["ready"].(float64) != 1 || r.body["open"].(float64) != 2 {
		t.Fatalf("stats: %s", r.raw)
	}

	// Admin: statuses require admin scope.
	if r := e.do(e.agent, "PATCH", "/v1/settings", `{"strict_labels":true}`); r.code != 403 {
		t.Fatalf("agent changed settings: %d", r.code)
	}
	if r := e.do(e.admin, "PATCH", "/v1/settings", `{"strict_labels":true}`); r.code != 200 {
		t.Fatalf("settings: %d %s", r.code, r.raw)
	}
	r = e.do(e.agent, "POST", "/v1/tickets", `{"title":"x","labels":["area:auht"]}`)
	if r.code != 422 || !strings.Contains(r.raw, "area:auth") {
		t.Fatalf("strict suggestion: %d %s", r.code, r.raw)
	}
}

func TestSSEWatch(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", e.srv.URL+"/v1/watch?since="+itoa(e.cursor()), nil) // past the setup
	req.Header.Set("Authorization", "Bearer "+e.agent)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	// Joined on every exit path, ahead of the cleanup that closes the server
	// (T-156, T-159).
	errc := make(chan error, 1)
	go func() {
		r, err := e.doErr(e.agent, "POST", "/v1/tickets", `{"title":"watched"}`)
		if err == nil && r.code != 201 {
			err = fmt.Errorf("create: %d %s", r.code, r.raw)
		}
		errc <- err
	}()
	defer func() {
		if err := <-errc; err != nil {
			t.Errorf("background create: %v", err)
		}
	}()
	sc := bufio.NewScanner(res.Body)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "data: ") {
			if !strings.Contains(line, `"type":"ticket.created"`) || !strings.Contains(line, `"id":"T-1"`) {
				t.Fatalf("unexpected event %s", line)
			}
			return
		}
	}
	t.Fatalf("stream ended: %v", sc.Err())
}

// Revoking a token ends its open SSE stream before the next event (T-207).
func TestSSEWatchStopsOnRevocation(t *testing.T) {
	e := newEnv(t)
	a, err := e.svc.Ctl.Authenticate(e.read)
	if err != nil {
		t.Fatal(err)
	}
	tok, info, err := e.svc.Ctl.CreateToken(a.Workspace, "watcher", model.ScopeRead)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", e.srv.URL+"/v1/watch?since="+itoa(e.cursor()), nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("watch: %d", res.StatusCode)
	}
	sc := bufio.NewScanner(res.Body)
	if !sc.Scan() || !strings.HasPrefix(sc.Text(), ": cursor ") {
		t.Fatalf("want the cursor comment first, got %q (%v)", sc.Text(), sc.Err())
	}
	if err := e.svc.Ctl.RevokeToken(control.ServerAdmin, a.Workspace, info.ID); err != nil {
		t.Fatal(err)
	}
	if r := e.do(e.agent, "POST", "/v1/tickets", `{"title":"secret"}`); r.code != 201 {
		t.Fatalf("create: %d %s", r.code, r.raw)
	}
	for sc.Scan() {
		if line := sc.Text(); strings.HasPrefix(line, "data: ") {
			t.Fatalf("revoked token received %s", line)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("stream did not end after revocation: %v", err)
	}
}

// exclude_actors drops events by the named principals (me is the caller) on
// both change feeds, so a commander can ignore its own workers' comments.
func TestChangesExcludeActors(t *testing.T) {
	e := newEnv(t)
	if r := e.do(e.agent, "POST", "/v1/tickets", `{"title":"t"}`); r.code != 201 {
		t.Fatal(r.raw)
	}
	e.do(e.agent, "POST", "/v1/tickets/T-1/comments", `{"body":"mine"}`)
	e.do(e.admin, "POST", "/v1/tickets/T-1/comments", `{"body":"outside"}`)
	actors := func(r resp) string {
		var out []string
		for _, ev := range r.body["events"].([]any) {
			m := ev.(map[string]any)
			out = append(out, m["actor"].(string)+":"+m["data"].(map[string]any)["body"].(string))
		}
		return strings.Join(out, ",")
	}
	for q, want := range map[string]string{
		"":                                       "agent-1:mine,root:outside",
		"&exclude_actors=me":                     "root:outside",
		"&exclude_actors=agent-1":                "root:outside",
		"&exclude_actors=agent-1,root":           "",
		"&exclude_actors=me&exclude_actors=root": "",
	} {
		r := e.do(e.agent, "GET", "/v1/changes?since=1&types=comment.added"+q, nil)
		if r.code != 200 || actors(r) != want {
			t.Errorf("changes%s: want %q, got %d %s", q, want, r.code, r.raw)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", e.srv.URL+"/v1/watch?since=1&types=comment.added&exclude_actors=me", nil)
	req.Header.Set("Authorization", "Bearer "+e.agent)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	sc := bufio.NewScanner(res.Body)
	for sc.Scan() {
		if line, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
			if !strings.Contains(line, `"actor":"root"`) || !strings.Contains(line, `"outside"`) {
				t.Fatalf("watch: want root's comment first, got %s", line)
			}
			return
		}
	}
	t.Fatalf("watch ended: %v", sc.Err())
}

// An outcome comment (T-224) reads back with its outcome, an invalid one is
// refused, and types=comment.outcome delivers only outcome comments, which
// exclude_actors deliberately doesn't drop.
func TestCommentOutcome(t *testing.T) {
	e := newEnv(t)
	if r := e.do(e.agent, "POST", "/v1/tickets", `{"title":"t"}`); r.code != 201 {
		t.Fatal(r.raw)
	}
	since := itoa(e.cursor())
	e.do(e.agent, "POST", "/v1/tickets/T-1/comments", `{"body":"note"}`)
	if r := e.do(e.agent, "POST", "/v1/tickets/T-1/comments", `{"body":"built","outcome":"passed"}`); r.code != 201 {
		t.Fatal(r.raw)
	}
	e.do(e.admin, "POST", "/v1/tickets/T-1/comments", `{"body":"outside"}`)
	if r := e.do(e.agent, "POST", "/v1/tickets/T-1/comments", `{"body":"x","outcome":"done"}`); r.code != 400 || !strings.Contains(r.raw, "outcome is passed or failed") {
		t.Fatalf("outcome done: %d %s", r.code, r.raw)
	}
	r := e.do(e.agent, "GET", "/v1/tickets/T-1/comments", nil)
	if !strings.Contains(r.raw, `"body":"note","created_at"`) || !strings.Contains(r.raw, `"body":"built","outcome":"passed"`) {
		t.Fatalf("comments: %s", r.raw)
	}
	bodies := func(r resp) string {
		var out []string
		for _, ev := range r.body["events"].([]any) {
			out = append(out, ev.(map[string]any)["data"].(map[string]any)["body"].(string))
		}
		return strings.Join(out, ",")
	}
	for q, want := range map[string]string{
		"types=comment.outcome":                                 "built",
		"types=comment.outcome&exclude_actors=me":               "built",
		"types=comment.added,comment.outcome&exclude_actors=me": "built,outside",
		"types=comment.added&exclude_actors=me":                 "outside",
		"types=comment.outcome&ids=T-2":                         "",
	} {
		if r := e.do(e.agent, "GET", "/v1/changes?since="+since+"&"+q, nil); r.code != 200 || bodies(r) != want {
			t.Errorf("changes?%s: want %q, got %d %s", q, want, r.code, r.raw)
		}
	}
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

// cursor is the workspace's current event seq.
func (e *env) cursor() int {
	e.t.Helper()
	r := e.do(e.read, "GET", "/v1/stats", nil)
	if r.code != 200 {
		e.t.Fatalf("stats: %d %s", r.code, r.raw)
	}
	return int(r.body["cursor"].(float64))
}

// A cursor that is not part of the server's history (restored from a
// backup) is rejected with 410 cursor_reset instead of silently skipping
// or misapplying events.
func TestChangesCursorReset(t *testing.T) {
	e := newEnv(t)
	base := e.cursor() // the setup: members joining, project.created
	for i := 0; i < 3; i++ {
		if r := e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "t" + itoa(i)}); r.code != 201 {
			t.Fatal(r.raw)
		}
	}
	r := e.do(e.read, "GET", "/v1/changes?since="+itoa(base), nil)
	ts, _ := r.body["cursor_ts"].(string)
	last := base + 3
	if r.code != 200 || int(r.body["cursor"].(float64)) != last || ts == "" {
		t.Fatalf("want cursor %d with cursor_ts: %s", last, r.raw)
	}
	q := url.Values{"since": {itoa(last)}, "since_ts": {ts}}
	if r := e.do(e.read, "GET", "/v1/changes?"+q.Encode(), nil); r.code != 200 {
		t.Fatalf("valid cursor rejected: %s", r.raw)
	}
	// Also valid when the event is no longer in the in-memory ring.
	if r := e.do(e.read, "GET", "/v1/changes?since=1", nil); r.code != 200 {
		t.Fatal(r.raw)
	}

	for name, q := range map[string]url.Values{
		"ahead":           {"since": {itoa(last + 5)}},
		"different event": {"since": {itoa(last)}, "since_ts": {"2001-01-01T00:00:00Z"}},
	} {
		for _, path := range []string{"/v1/changes?", "/v1/watch?"} {
			r := e.do(e.read, "GET", path+q.Encode(), nil)
			if r.code != 410 || r.errCode() != "cursor_reset" {
				t.Errorf("%s %s: want 410 cursor_reset, got %d %s", name, path, r.code, r.raw)
			}
		}
	}
	if r := e.do(e.read, "GET", "/v1/changes?since=1&since_ts=yesterday", nil); r.code != 400 {
		t.Errorf("bad since_ts: want 400, got %d", r.code)
	}
}

// A query string with a pair url.ParseQuery can't decode (a bad escape, a ;
// separator) is rejected on every route rather than dropped, which would
// silently widen a filter or reset a cursor to "now" (T-51).
func TestMalformedQuery(t *testing.T) {
	e := newEnv(t)
	for _, ls := range []string{`["kind:bug"]`, `["kind:feature"]`} {
		if r := e.do(e.agent, "POST", "/v1/tickets", `{"title":"t","labels":`+ls+`}`); r.code != 201 {
			t.Fatalf("create: %d %s", r.code, r.raw)
		}
	}
	if r := e.do(e.read, "GET", "/v1/tickets?label=kind:bug", nil); r.code != 200 || len(r.body["items"].([]any)) != 1 {
		t.Fatalf("well-formed filter: %d %s", r.code, r.raw)
	}
	for _, c := range []struct{ tok, method, path string }{
		{e.read, "GET", "/v1/tickets?label=kind:bug%"},
		{e.read, "GET", "/v1/tickets?label=kind:bug;label=x"},
		{e.read, "GET", "/v1/tickets?label=kind:bug&status=%zz"},
		{e.read, "GET", "/v1/tickets/T-1?fields=all%"},
		{e.read, "GET", "/v1/changes?since=%zz"},
		{e.read, "GET", "/v1/changes?wait=1s&since=1;"},
		{e.read, "GET", "/v1/ws?since=1%"},
		{e.read, "GET", "/v1/labels?in=kind:*%"},
		{e.admin, "DELETE", "/v1/tickets/T-2?if_version=1;"},
		{"", "DELETE", "/v1/session?x=%"},
	} {
		if r := e.do(c.tok, c.method, c.path, nil); r.code != 400 || r.errCode() != model.CodeInvalid {
			t.Errorf("%s %s: got %d %s, want 400 invalid", c.method, c.path, r.code, r.raw)
		}
	}
	// The delete above was refused, not applied.
	if r := e.do(e.read, "GET", "/v1/tickets/T-2", nil); r.code != 200 {
		t.Errorf("T-2 after a refused delete: %d %s", r.code, r.raw)
	}
	// Authentication still comes first.
	if r := e.do("", "GET", "/v1/tickets?label=%", nil); r.code != 401 {
		t.Errorf("no token: got %d %s, want 401", r.code, r.raw)
	}
}

// A query parameter the route doesn't declare is rejected, not ignored:
// labels= (the MCP tool's name) for label= would otherwise return the whole
// board (T-229).
func TestUnknownQueryParam(t *testing.T) {
	e := newEnv(t)
	for _, ls := range []string{`["kind:bug"]`, `["kind:feature"]`} {
		if r := e.do(e.agent, "POST", "/v1/tickets", `{"title":"t","labels":`+ls+`}`); r.code != 201 {
			t.Fatalf("create: %d %s", r.code, r.raw)
		}
	}
	for _, path := range []string{"/v1/tickets?label=kind:bug", "/v1/labels?in=kind:*", "/v1/tickets/T-1?fields=all"} {
		if r := e.do(e.read, "GET", path, nil); r.code != 200 {
			t.Errorf("%s: %d %s", path, r.code, r.raw)
		}
	}
	r := e.do(e.read, "GET", "/v1/tickets?labels=kind:bug&label=kind:bug&zzz=1", nil)
	if r.code != 400 || r.errCode() != model.CodeInvalid {
		t.Fatalf("labels=: got %d %s, want 400 invalid", r.code, r.raw)
	}
	er := r.body["error"].(map[string]any)
	if er["message"] != `unknown query parameter "labels"` || !strings.Contains(er["hint"].(string), "label, leased") {
		t.Errorf("labels=: %s", r.raw)
	}
	for _, c := range []struct{ tok, path, hint string }{
		{e.read, "/v1/agents/passed?project=T", "this route takes no query parameters"},
		{e.read, "/v1/labels?not=kind:*", "known: in, not_in"},
		{"", "/v1/cli?platform=x", "known: arch, os"},
	} {
		r := e.do(c.tok, "GET", c.path, nil)
		if r.code != 400 || r.errCode() != model.CodeInvalid || r.body["error"].(map[string]any)["hint"] != c.hint {
			t.Errorf("%s: got %d %s, want 400 invalid with hint %q", c.path, r.code, r.raw, c.hint)
		}
	}
	// Authentication still comes first.
	if r := e.do("", "GET", "/v1/tickets?labels=x", nil); r.code != 401 {
		t.Errorf("no token: got %d %s, want 401", r.code, r.raw)
	}
}

// A body is one JSON value: anything after it is rejected, not ignored.
func TestTrailingJSONBody(t *testing.T) {
	e := newEnv(t)
	for _, body := range []string{`{"title":"x"} {"if_version":3}`, `{"title":"x"}garbage`} {
		if r := e.do(e.agent, "POST", "/v1/tickets", body); r.code != 400 || r.errCode() != model.CodeInvalid || !strings.Contains(r.raw, "trailing data") {
			t.Errorf("create with %s: got %d %s, want 400 trailing data", body, r.code, r.raw)
		}
	}
	r := e.do(e.agent, "POST", "/v1/tickets", "{\"title\":\"x\"}\n")
	if r.code != 201 {
		t.Fatalf("create with a trailing newline: %d %s", r.code, r.raw)
	}
	id := r.body["id"].(string)
	if r := e.do(e.agent, "PATCH", "/v1/tickets/"+id, `{"title":"y"} {"if_version":99}`); r.code != 400 || !strings.Contains(r.raw, "trailing data") {
		t.Errorf("update with a second object: got %d %s, want 400 trailing data", r.code, r.raw)
	}
	if r := e.do(e.read, "GET", "/v1/tickets/"+id, nil); r.code != 200 || r.body["title"] != "x" {
		t.Errorf("%s after a refused update: %d %s", id, r.code, r.raw)
	}
}

func TestHTTPDelete(t *testing.T) {
	e := newEnv(t)
	e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "dep"})                                 // T-1
	e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "user", "depends_on": []string{"T-1"}}) // T-2
	e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "oops"})                                // T-3
	e.do(e.agent, "POST", "/v1/tickets/T-3/comments", map[string]any{"body": "c"})
	e.do(e.agent, "POST", "/v1/tickets/T-2/comments", map[string]any{"body": "wrong-note"}) // comment 2

	// A deleted comment leaves the ticket's history; its comment.deleted stays.
	if r := e.do(e.admin, "DELETE", "/v1/tickets/T-2/comments/2", nil); r.code != 200 {
		t.Fatalf("delete comment: %d %s", r.code, r.raw)
	}
	if r := e.do(e.agent, "GET", "/v1/tickets/T-2/history", nil); r.code != 200 || strings.Contains(r.raw, "wrong-note") ||
		!strings.Contains(r.raw, `"type":"comment.deleted"`) || !strings.Contains(r.raw, `"type":"ticket.created"`) {
		t.Fatalf("history after comment delete: %d %s", r.code, r.raw)
	}

	// A write token deletes its own comment, not someone else's.
	e.do(e.admin, "POST", "/v1/tickets/T-3/comments", map[string]any{"body": "admin's"}) // comment 3
	if r := e.do(e.agent, "DELETE", "/v1/tickets/T-3/comments/3", nil); r.code != 403 || !strings.Contains(r.raw, "only the comment's author or an admin") {
		t.Fatalf("someone else's comment: %d %s", r.code, r.raw)
	}
	if r := e.do(e.agent, "DELETE", "/v1/tickets/T-3/comments/1", nil); r.code != 200 {
		t.Fatalf("own comment: %d %s", r.code, r.raw)
	}

	// A write token is forbidden to delete a ticket and told to cancel instead.
	r := e.do(e.agent, "DELETE", "/v1/tickets/T-3?if_version=1", nil)
	if r.code != 403 || !strings.Contains(r.raw, "cancel it instead") {
		t.Fatalf("write token: %d %s", r.code, r.raw)
	}
	// Open dependents block, and are named.
	r = e.do(e.admin, "DELETE", "/v1/tickets/T-1?if_version=1", nil)
	if r.code != 409 || r.errCode() != "in_use" || !strings.Contains(r.raw, `"dependents":["T-2"]`) {
		t.Fatalf("open dependent: %d %s", r.code, r.raw)
	}
	// Leased by someone else: refused, naming the holder.
	if r := e.do(e.agent, "POST", "/v1/tickets/claim", map[string]any{"ids": []string{"T-3"}}); r.code != 200 || !strings.Contains(r.raw, `"holder":"agent-1"`) {
		t.Fatalf("claim T-3: %d %s", r.code, r.raw)
	}
	r = e.do(e.admin, "DELETE", "/v1/tickets/T-3?if_version=1", nil)
	if r.code != 409 || r.errCode() != "lease_held" || !strings.Contains(r.raw, "agent-1") {
		t.Fatalf("foreign lease: %d %s", r.code, r.raw)
	}
	e.do(e.agent, "POST", "/v1/tickets/T-3/release", nil)
	// If-Match works as the version, and the delete is idempotent by key.
	r = e.do(e.admin, "DELETE", "/v1/tickets/T-3", nil, "If-Match", "1", "Idempotency-Key", "d1")
	if r.code != 200 || r.raw != `{"id":"T-3","deleted":true}`+"\n" && r.raw != `{"id":"T-3","deleted":true}` {
		t.Fatalf("delete: %d %q", r.code, r.raw)
	}
	if r2 := e.do(e.admin, "DELETE", "/v1/tickets/T-3", nil, "If-Match", "1", "Idempotency-Key", "d1"); r2.code != 200 || r2.raw != r.raw {
		t.Fatalf("idempotent replay: %d %s", r2.code, r2.raw)
	}
	for _, p := range []string{"/v1/tickets/T-3", "/v1/tickets/T-3/comments", "/v1/tickets/T-3/history"} {
		if r := e.do(e.agent, "GET", p, nil); r.code != 404 {
			t.Fatalf("GET %s after delete: %d %s", p, r.code, r.raw)
		}
	}
	// The event reaches the change feed; the next create gets a fresh id.
	r = e.do(e.agent, "GET", "/v1/changes?since=0&limit=100", nil)
	if !strings.Contains(r.raw, `"type":"ticket.deleted","id":"T-3","data":{"version":1}`) {
		t.Fatalf("changes: %s", r.raw)
	}
	r = e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "next"})
	if r.body["id"] != "T-4" {
		t.Fatalf("id reused: %s", r.raw)
	}
}

// A search over store.SearchCap matches is refused with too_broad (422) and a
// hint, never answered with an arbitrary subset; a narrower one still works.
// One over store.SearchMaxWords words is invalid.
func TestSearchTooBroad(t *testing.T) {
	e := newEnv(t)
	if r := e.do(e.agent, "POST", "/v1/tickets", `{"title":"zzbroad zznarrow"}`); r.code != 201 {
		t.Fatalf("create: %d %s", r.code, r.raw)
	}
	// Index rows straight into FTS: 10k real tickets would be too slow here.
	db, err := sql.Open("sqlite3", "file:"+e.reg.Path(e.ws)+"?_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 1000; i < 1000+store.SearchCap; i++ {
		if _, err := tx.Exec(`INSERT INTO tickets_fts(rowid, title, body) VALUES (?, 'zzbroad', '')`, i); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	r := e.do(e.agent, "GET", "/v1/tickets?q=zzbroad", nil)
	if r.code != 422 || r.errCode() != model.CodeTooBroad {
		t.Fatalf("broad search: %d %s", r.code, r.raw)
	}
	if er := r.body["error"].(map[string]any); er["message"] == "" || er["hint"] == nil {
		t.Fatalf("broad search error shape: %s", r.raw)
	}
	r = e.do(e.agent, "GET", "/v1/tickets?q=zzbroad&order=relevance", nil)
	if r.code != 422 || r.errCode() != model.CodeTooBroad {
		t.Fatalf("broad search, order=relevance: %d %s", r.code, r.raw)
	}
	// A bad filter is reported ahead of too_broad.
	r = e.do(e.agent, "GET", "/v1/tickets?q=zzbroad&status=bogus", nil)
	if r.code != 400 || r.errCode() != model.CodeInvalid {
		t.Fatalf("broad search, bad status: %d %s", r.code, r.raw)
	}
	r = e.do(e.agent, "GET", "/v1/tickets?q=zznarrow", nil)
	if r.code != 200 || r.body["total"].(float64) != 1 {
		t.Fatalf("narrow search: %d %s", r.code, r.raw)
	}
	// Search text over the word cap is invalid (400), never internal (T-211).
	long := strings.Repeat("zznarrow+", store.SearchMaxWords+1)
	r = e.do(e.agent, "GET", "/v1/tickets?q="+long, nil)
	if r.code != 400 || r.errCode() != model.CodeInvalid {
		t.Fatalf("search over %d words: %d %s", store.SearchMaxWords, r.code, r.raw)
	}
}

// With q, hits come best first unless an order is given, and page by
// position (T-71). A search no ticket has every word of falls back to any
// word and says so; match=all (the web box) never does.
func TestSearchRelevance(t *testing.T) {
	e := newEnv(t)
	create := func(body string) string {
		r := e.do(e.agent, "POST", "/v1/tickets", body)
		if r.code != 201 {
			t.Fatalf("create: %d %s", r.code, r.raw)
		}
		return r.body["id"].(string)
	}
	inBody := create(`{"title":"unrelated","body":"` + strings.Repeat("words about other things ", 20) + `quokka"}`)
	inTitle := create(`{"title":"quokka habitat","labels":["zz:title"]}`)
	other := create(`{"title":"wombat burrow"}`)
	ids := func(r resp) []string {
		var out []string
		for _, it := range r.body["items"].([]any) {
			out = append(out, it.(map[string]any)["id"].(string))
		}
		return out
	}
	get := func(path string, code int) resp {
		t.Helper()
		r := e.do(e.agent, "GET", path, nil)
		if r.code != code {
			t.Fatalf("GET %s: %d %s", path, r.code, r.raw)
		}
		return r
	}

	r := get("/v1/tickets?q=quokka", 200)
	if got := ids(r); !slices.Equal(got, []string{inTitle, inBody}) || r.body["match"] != nil {
		t.Fatalf("relevance: %v %s", got, r.raw)
	}
	r = get("/v1/tickets?q=quokka&limit=1", 200)
	next, _ := r.body["next_cursor"].(string)
	if got := ids(r); !slices.Equal(got, []string{inTitle}) || next == "" {
		t.Fatalf("page 1: %v %s", got, r.raw)
	}
	r = get("/v1/tickets?q=quokka&limit=1&cursor="+next, 200)
	if got := ids(r); !slices.Equal(got, []string{inBody}) || r.body["next_cursor"] != nil {
		t.Fatalf("page 2: %v %s", got, r.raw)
	}
	if got := ids(get("/v1/tickets?q=quokka&order=n", 200)); !slices.Equal(got, []string{inBody, inTitle}) {
		t.Fatalf("order=n: %v", got)
	}

	r = get("/v1/tickets?q=quokka+wombat", 200)
	if got := ids(r); r.body["match"] != "any" || len(got) != 3 || !slices.Contains(got, other) {
		t.Fatalf("fallback: %v %s", got, r.raw)
	}
	r = get("/v1/tickets?q=quokka+wombat&match=all&order=n", 200)
	if r.body["total"].(float64) != 0 || r.body["match"] != nil {
		t.Fatalf("match=all: %s", r.raw)
	}
	// A few every-word hits come first, then partial matches (T-131);
	// every_word says where they end. An explicit order appends nothing.
	r = get("/v1/tickets?q=quokka+habitat", 200)
	if got := ids(r); !slices.Equal(got, []string{inTitle, inBody}) || r.body["match"] != "any" || r.body["every_word"] != 1.0 {
		t.Fatalf("partial matches: %v %s", got, r.raw)
	}
	r = get("/v1/tickets?q=quokka+habitat&order=n", 200)
	if got := ids(r); !slices.Equal(got, []string{inTitle}) || r.body["match"] != nil || r.body["every_word"] != nil {
		t.Fatalf("order=n: %v %s", got, r.raw)
	}
	// A filter that keeps no partial match leaves no flag.
	r = get("/v1/tickets?q=quokka+habitat&label=zz:title", 200)
	if got := ids(r); !slices.Equal(got, []string{inTitle}) || r.body["match"] != nil || r.body["every_word"] != nil {
		t.Fatalf("filtered to every-word hits: %v %s", got, r.raw)
	}

	if r := get("/v1/tickets?q=quokka&match=some", 400); r.errCode() != model.CodeInvalid {
		t.Fatalf("bad match: %s", r.raw)
	}
	if r := get("/v1/tickets?order=relevance", 400); r.errCode() != model.CodeInvalid {
		t.Fatalf("relevance without q: %s", r.raw)
	}
}

// GET /v1/labels filters by in / not_in patterns: exact, key:* and a
// trailing-* prefix. in keeps any match, not_in then drops any match.
func TestLabelFilters(t *testing.T) {
	e := newEnv(t)
	for _, ls := range []string{
		`["kind:bug","sprint:1"]`, `["kind:bug","sprint:2"]`, `["kind:feature","spring"]`,
		`["area:api","found-in:qa"]`,
	} {
		if r := e.do(e.agent, "POST", "/v1/tickets", `{"title":"t","labels":`+ls+`}`); r.code != 201 {
			t.Fatalf("create: %d %s", r.code, r.raw)
		}
	}
	list := func(q string) string {
		t.Helper()
		r := e.do(e.read, "GET", "/v1/labels"+q, nil)
		if r.code != 200 {
			t.Fatalf("%s: %d %s", q, r.code, r.raw)
		}
		var out []string
		for _, l := range r.body["labels"].([]any) {
			m := l.(map[string]any)
			out = append(out, m["name"].(string)+"="+strconv.Itoa(int(m["count"].(float64))))
		}
		return strings.Join(out, " ")
	}
	all := "kind:bug=2 sprint:1=1 sprint:2=1 kind:feature=1 spring=1 area:api=1 found-in:qa=1"
	for q, want := range map[string]string{
		"":                                     all,
		"?in=kind:bug":                         "kind:bug=2",
		"?in=sprint:*":                         "sprint:1=1 sprint:2=1",
		"?in=spr*":                             "sprint:1=1 sprint:2=1 spring=1",
		"?in=*":                                all,
		"?in=sprint:*&in=area:*":               "sprint:1=1 sprint:2=1 area:api=1",
		"?in=sprint:*,area:*":                  "sprint:1=1 sprint:2=1 area:api=1",
		"?in=+KIND:*+":                         "kind:bug=2 kind:feature=1",
		"?in=spr*&not_in=sprint:2":             "sprint:1=1 spring=1",
		"?in=sprint:1&not_in=sprint:*":         "",
		"?not_in=kind:*&not_in=sprint:*":       "spring=1 area:api=1 found-in:qa=1",
		"?in=nope":                             "",
		"?in=kind:&not_in=found-in:qa":         "",
		"?in=:*":                               "", // like query_tickets: an empty key matches nothing
		"?in=sprint:*&not_in=found-in:*&in=k*": "kind:bug=2 sprint:1=1 sprint:2=1 kind:feature=1",
	} {
		if got := list(q); got != want {
			t.Errorf("%q: got %q, want %q", q, got, want)
		}
	}
	// No match is an empty list, not null.
	if r := e.do(e.read, "GET", "/v1/labels?in=nope", nil); strings.TrimSpace(r.raw) != `{"labels":[]}` {
		t.Errorf("no match: %s", r.raw)
	}
	// Malformed pairs (a bad escape, a ; separator) are rejected, not
	// silently dropped into a wider list.
	for _, q := range []string{"?in=", "?in=a,,b", "?not_in=", "?in=a*b", "?in=*:*", "?label=x", "?in=a&fields=all",
		"?in=kind:*&not_in=kind:bug%", "?in=sprint:*;area:*"} {
		if r := e.do(e.read, "GET", "/v1/labels"+q, nil); r.code != 400 || r.errCode() != model.CodeInvalid {
			t.Errorf("%q: got %d %s, want 400 invalid", q, r.code, r.raw)
		}
	}
}

// addProject creates a project in workspace ws: there is no default, so a
// test names its own.
func addProject(t testing.TB, svc *api.Service, ws, prefix string) {
	t.Helper()
	a := model.Actor{Workspace: ws, Name: "root", Scope: model.ScopeAdmin}
	if _, err := svc.Write(context.Background(), a, model.ScopeAdmin, "", func(tx *engine.Tx) (any, error) {
		return tx.CreateProject(&engine.ProjectInput{Prefix: prefix, Name: prefix})
	}); err != nil {
		t.Fatal(err)
	}
}
