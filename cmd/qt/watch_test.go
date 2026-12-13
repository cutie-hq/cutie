package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/client"
	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/model"
	"github.com/cutie-hq/cutie/internal/tenant"
)

// watchEnv is a workspace with members root, agent-1, fred and boss (seqs
// 1-4), project T (seq 5) and ticket T-1 (seq 6), and two principals:
// agent-1 (the token qt runs with) and fred.
func watchEnv(t *testing.T) (agent, fred *client.Client) {
	t.Helper()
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
	agentTok, _, _ := ctl.CreateToken(w.ID, "agent-1", model.ScopeWrite)
	fredTok, _, _ := ctl.CreateToken(w.ID, "fred", model.ScopeWrite)
	adminTok, _, _ := ctl.CreateToken(w.ID, "boss", model.ScopeAdmin)
	prevAdmin := watchAdminToken
	watchAdminToken = adminTok
	t.Cleanup(func() { watchAdminToken = prevAdmin })
	svc := &api.Service{Ctl: ctl, Reg: reg}
	a := model.Actor{Workspace: w.ID, Name: "root", Scope: model.ScopeAdmin}
	if _, err := svc.Write(context.Background(), a, model.ScopeAdmin, "", func(tx *engine.Tx) (any, error) {
		for _, p := range []string{"agent-1", "fred", "boss"} {
			tx.AddMember(p)
		}
		return tx.CreateProject(&engine.ProjectInput{Prefix: "T", Name: "T"})
	}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer((&api.Server{Svc: svc}).Handler())
	t.Cleanup(func() { srv.Close(); reg.Close(); ctl.Close() })
	prev := tgt
	tgt = &target{url: srv.URL, token: agentTok}
	t.Cleanup(func() { tgt = prev })
	agent, fred = client.New(srv.URL, agentTok), client.New(srv.URL, fredTok)
	if _, err := agent.Create(context.Background(), map[string]any{"title": "t"}); err != nil {
		t.Fatal(err)
	}
	return agent, fred
}

// watchAdminToken is an admin principal ("boss") in watchEnv's workspace.
var watchAdminToken string

func comment(t *testing.T, c *client.Client, body string) {
	t.Helper()
	if err := c.Do(context.Background(), "POST", "/v1/tickets/T-1/comments", map[string]string{"body": body}, nil); err != nil {
		t.Fatal(err)
	}
}

func runWatch(args ...string) (stdout, stderr string, err error) {
	cmd := watchCmd()
	var o, e bytes.Buffer
	cmd.SetOut(&o)
	cmd.SetErr(&e)
	cmd.SetArgs(args)
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	err = cmd.Execute()
	// Lines start with the event's local time; drop it so tests can compare.
	return clockRE.ReplaceAllString(o.String(), ""), e.String(), err
}

var clockRE = regexp.MustCompile(`(?m)^\d\d:\d\d:\d\d `)

// --exclude-actor me drops this token's comments; --once prints the first
// outside one as a readable line and the cursor to resume from (its seq).
func TestWatchOnceExcludesMe(t *testing.T) {
	agent, fred := watchEnv(t)
	comment(t, agent, "mine")                                  // seq 7
	comment(t, fred, "please also\n\nhandle   the retry case") // seq 8
	comment(t, fred, "+1")                                     // seq 9
	out, errOut, err := runWatch("--since", "6", "--types", "comment.added", "--exclude-actor", "me", "--once", "--timeout", "5s")
	if err != nil || out != "T-1 fred commented: please also handle the retry case\n" || errOut != "(next: --since 8)\n" {
		t.Fatalf("got %q %q %v", out, errOut, err)
	}
	// Resuming from it delivers the next one.
	out, errOut, err = runWatch("--since", "8", "--types", "comment.added", "--exclude-actor", "me", "--once", "--timeout", "5s")
	if err != nil || out != "T-1 fred commented: +1\n" || errOut != "(next: --since 9)\n" {
		t.Fatalf("resume: got %q %q %v", out, errOut, err)
	}
	// --json is the raw event.
	asJSON = true
	defer func() { asJSON = false }()
	out, _, err = runWatch("--since", "8", "--once", "--timeout", "5s")
	var e client.Event
	if err != nil || json.Unmarshal([]byte(out), &e) != nil || e.Seq != 9 || e.Actor != "fred" {
		t.Fatalf("json: %q %v", out, err)
	}
}

// --types comment.outcome wakes on an outcome comment and not on an
// ordinary one, whoever posts it: --exclude-actor me never drops it (T-224).
func TestWatchOutcome(t *testing.T) {
	agent, fred := watchEnv(t)
	comment(t, agent, "mine")                                                                                                                                   // seq 7
	comment(t, fred, "an outside note")                                                                                                                         // seq 8
	if err := agent.Do(context.Background(), "POST", "/v1/tickets/T-1/comments", map[string]string{"body": "built it", "outcome": "passed"}, nil); err != nil { // seq 9
		t.Fatal(err)
	}
	out, errOut, err := runWatch("--since", "6", "--ids", "T-1", "--types", "comment.outcome", "--exclude-actor", "me", "--once", "--timeout", "5s")
	if err != nil || out != "T-1 agent-1 outcome passed: built it\n" || errOut != "(next: --since 9)\n" {
		t.Fatalf("outcomes only: got %q %q %v", out, errOut, err)
	}
	// With comment.added too: outside comments, and still my own outcome.
	out, _, err = runWatch("--since", "6", "--ids", "T-1", "--types", "comment.added,comment.outcome", "--exclude-actor", "me", "--once", "--timeout", "5s")
	if err != nil || out != "T-1 fred commented: an outside note\n" {
		t.Fatalf("outside first: got %q %v", out, err)
	}
	out, _, err = runWatch("--since", "8", "--ids", "T-1", "--types", "comment.added,comment.outcome", "--exclude-actor", "me", "--once", "--timeout", "5s")
	if err != nil || out != "T-1 agent-1 outcome passed: built it\n" {
		t.Fatalf("own outcome: got %q %v", out, err)
	}
}

// --timeout with nothing matching exits cleanly with an empty stdout and
// the stream position, here the cursor at connect.
func TestWatchTimeout(t *testing.T) {
	agent, _ := watchEnv(t)
	comment(t, agent, "mine") // seq 7
	t0 := time.Now()
	out, errOut, err := runWatch("--types", "comment.added", "--exclude-actor", "me", "--once", "--timeout", "300ms")
	if err != nil || out != "" || errOut != "(next: --since 7)\n" || time.Since(t0) > 3*time.Second {
		t.Fatalf("got %q %q %v after %s", out, errOut, err, time.Since(t0))
	}
}

// A cursor outside the server's history fails with a clear message.
func TestWatchCursorReset(t *testing.T) {
	watchEnv(t)
	_, _, err := runWatch("--since", "99", "--once", "--timeout", "5s")
	if err == nil || !strings.Contains(err.Error(), "cursor_reset") || !strings.Contains(err.Error(), "without --since") {
		t.Fatalf("want cursor_reset, got %v", err)
	}
}

// A watch that never reached the server fails with the cause instead of
// printing a cursor, as if the window had been quiet.
func TestWatchUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	prev := tgt
	tgt = &target{url: srv.URL, token: "cutie_x"}
	t.Cleanup(func() { tgt = prev })
	_, errOut, err := runWatch("--since", "5", "--once", "--timeout", "500ms")
	if err == nil || strings.Contains(errOut, "next:") {
		t.Fatalf("want an error and no cursor, got %q %v", errOut, err)
	}
}

func TestWatchLine(t *testing.T) {
	ts := time.Date(2026, 11, 15, 16, 45, 39, 0, time.Local)
	exp := ts.Add(30 * time.Minute).UTC().Format(time.RFC3339Nano)
	long := strings.Repeat("é", 250)
	for _, c := range []struct{ typ, id, data, want string }{
		{"comment.added", "T-12", `{"body":"` + long + `","comment":3}`, "commented: " + strings.Repeat("é", 200) + "…"},
		{"comment.added", "T-12", `{"body":"two\n  lines","comment":3}`, "commented: two lines"},
		{"comment.added", "T-12", `{"body":"all green","comment":4,"outcome":"passed"}`, "outcome passed: all green"},
		{"ticket.created", "T-75", `{"priority":2,"status":"backlog","status_id":1,"title":"Another","version":1}`, `created "Another" (backlog, p2)`},
		{"ticket.updated", "T-75", `{"status":"done","status_id":5,"assignee":"","labels":["a","b"],"body":"x","version":2}`, "updated status=done assignee=- labels=a,b body"},
		{"ticket.deleted", "T-75", `{"version":1}`, "deleted"},
		{"lease.acquired", "T-12", `{"holder":"alice","status":"todo","status_id":2,"expires_at":"` + exp + `"}`, "leased todo until 17:15:39"},
		{"lease.released", "T-12", `{"holder":"bob","reason":"status_changed"}`, "released the lease of bob (status changed)"},
		{"project.created", "", `{"prefix":"OPS"}`, `project.created {"prefix":"OPS"}`},
	} {
		e := client.Event{Seq: 9, TS: ts, Type: c.typ, ID: c.id, Actor: "alice", Data: json.RawMessage(c.data)}
		want := "16:45:39 "
		if c.id != "" {
			want += c.id + " "
		}
		want += "alice " + c.want
		if got := eventLine(e, clock); got != want {
			t.Errorf("%s:\n got %q\nwant %q", c.typ, got, want)
		}
	}
}

// cursorNow is the board's current cursor.
func cursorNow(t *testing.T, c *client.Client) string {
	t.Helper()
	ch, err := c.Changes(context.Background(), nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return strconv.FormatUint(ch.Cursor, 10)
}

// --until ID[:STATUS] waits for the ticket to get there: at once when it
// already is, on the event that takes it there, or fails at --timeout.
func TestWatchUntil(t *testing.T) {
	agent, _ := watchEnv(t)
	ctx := context.Background()
	if out, _, err := runWatch("--until", "t-1:todo"); err != nil || out != "T-1 todo\n" {
		t.Fatalf("already there: %q %v", out, err)
	}
	if _, _, err := runWatch("--until", "T-1:nope"); err == nil || !strings.Contains(err.Error(), "statuses: backlog, todo") {
		t.Fatalf("unknown status: %v", err)
	}
	if _, errOut, err := runWatch("--until", "T-1", "--timeout", "300ms"); err == nil || err.Error() != "T-1 is not done or cancelled yet" || !strings.HasPrefix(errOut, "(next: --since ") {
		t.Fatalf("timeout: %q %v", errOut, err)
	}
	go func() {
		time.Sleep(200 * time.Millisecond)
		agent.Do(ctx, "PATCH", "/v1/tickets/T-1", map[string]any{"status": "in_progress"}, nil)
		agent.Complete(ctx, "T-1", "")
	}()
	out, errOut, err := runWatch("--until", "T-1", "--timeout", "10s")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	last := lines[len(lines)-1] // the event, or the state if the watch started late
	if err != nil || !(last == "T-1 agent-1 updated status=done" || last == "T-1 done") || !strings.HasPrefix(errOut, "(next: --since ") {
		t.Fatalf("until done: %q %q %v", out, errOut, err)
	}
}

// --label shows the events of tickets with the labels, including the one
// that adds them; the default project filters unless --all-projects.
func TestWatchLabels(t *testing.T) {
	agent, _ := watchEnv(t)
	ctx := context.Background()
	agent.Create(ctx, map[string]any{"title": "labelled", "labels": []string{"area:x"}}) // T-2
	since := cursorNow(t, agent)
	comment(t, agent, "skip me") // on T-1, unlabelled
	if err := agent.Do(ctx, "POST", "/v1/tickets/T-2/comments", map[string]string{"body": "keep"}, nil); err != nil {
		t.Fatal(err)
	}
	if out, _, err := runWatch("--label", "area:*", "--since", since, "--once", "--timeout", "5s"); err != nil || out != "T-2 agent-1 commented: keep\n" {
		t.Fatalf("label: %q %v", out, err)
	}
	since = cursorNow(t, agent)
	if err := agent.Do(ctx, "PATCH", "/v1/tickets/T-1", map[string]any{"add_labels": []string{"area:y"}}, nil); err != nil {
		t.Fatal(err)
	}
	if out, _, err := runWatch("--label", "area:*", "--since", since, "--once", "--timeout", "5s"); err != nil || !strings.HasPrefix(out, "T-1 agent-1 updated labels=") {
		t.Fatalf("label added: %q %v", out, err)
	}

	tgt.project = "NOPE"
	defer func() { tgt.project = "" }()
	if _, _, err := runWatch("--once", "--timeout", "2s"); err == nil || !strings.Contains(err.Error(), "NOPE") {
		t.Fatalf("default project: %v", err)
	}
	if _, _, err := runWatch("--all-projects", "--since", "1", "--once", "--timeout", "5s"); err != nil {
		t.Fatalf("--all-projects: %v", err)
	}
}

// --- --hold ---------------------------------------------------------------

func claimT1(t *testing.T, c *client.Client, ttl string) {
	t.Helper()
	if err := c.Do(context.Background(), "POST", "/v1/tickets/claim", client.ClaimIDsRequest{IDs: []string{"T-1"}, TTL: ttl}, nil); err != nil {
		t.Fatal(err)
	}
}

func leaseT1(t *testing.T, c *client.Client) *client.Lease {
	t.Helper()
	tk, err := c.Get(context.Background(), "T-1", "lease")
	if err != nil {
		t.Fatal(err)
	}
	return tk.Lease
}

func exitCode(err error) int {
	var x exitError
	if errors.As(err, &x) {
		return x.code
	}
	if err != nil {
		return 1
	}
	return 0
}

// --hold keeps a 5 s lease alive past its ttl, renewing it at half that.
func TestWatchHoldRenews(t *testing.T) {
	agent, _ := watchEnv(t)
	claimT1(t, agent, "5s")
	out, errOut, err := runWatch("--ids", "T-1", "--hold", "--types", "comment.added", "--timeout", "7s")
	if err != nil || out != "" || !strings.HasPrefix(errOut, "(next: --since ") {
		t.Fatalf("got %q %q %v", out, errOut, err)
	}
	l := leaseT1(t, agent)
	if l == nil || l.Holder != "agent-1" || time.Until(l.ExpiresAt) <= 0 {
		t.Fatalf("lease after 7 s of a 5 s ttl: %+v", l)
	}
	var zero uint64
	ch, err := agent.Changes(context.Background(), &zero, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	renewed := 0
	for _, e := range ch.Events {
		if e.Type == "lease.renewed" {
			renewed++
		}
	}
	if renewed < 3 { // at 0, ~2.5 s and ~5 s
		t.Fatalf("want at least 3 renewals, got %d", renewed)
	}
	// --until's ticket is watched, not held: T-2 has no lease, and that's fine.
	if _, err := agent.Create(context.Background(), map[string]any{"title": "dep"}); err != nil {
		t.Fatal(err)
	}
	out, _, err = runWatch("--ids", "T-1", "--hold", "--until", "T-2", "--types", "comment.added", "--timeout", "1s")
	if exitCode(err) != 1 || out != "" || !strings.Contains(err.Error(), "T-2 is not") {
		t.Fatalf("--until T-2: got %q %v", out, err)
	}
}

// --hold only renews: a lease that isn't yours, or no lease at all, exits 3
// at once with the reason, and nothing is claimed. An admin's heartbeat
// would renew anyone's lease, so the holder is checked first.
func TestWatchHoldNotHeld(t *testing.T) {
	agent, fred := watchEnv(t)
	out, errOut, err := runWatch("--ids", "T-1", "--hold", "--since", "2", "--timeout", "5s")
	if exitCode(err) != exitLeaseLost || out != "T-1 lease lost: no active lease\n" || errOut != "(next: --since 2)\n" {
		t.Fatalf("unleased: got %q %q %v", out, errOut, err)
	}
	if l := leaseT1(t, agent); l != nil {
		t.Fatalf("--hold claimed it: %+v", l)
	}
	claimT1(t, fred, "60s")
	before := leaseT1(t, agent).ExpiresAt
	out, _, err = runWatch("--ids", "T-1", "--hold", "--timeout", "5s")
	if exitCode(err) != exitLeaseLost || out != "T-1 lease lost: leased by fred\n" {
		t.Fatalf("fred's: got %q %v", out, err)
	}
	tgt.token = watchAdminToken
	out, _, err = runWatch("--ids", "T-1", "--hold", "--timeout", "5s")
	if exitCode(err) != exitLeaseLost || out != "T-1 lease lost: leased by fred\n" {
		t.Fatalf("admin: got %q %v", out, err)
	}
	if l := leaseT1(t, agent); l.Holder != "fred" || !l.ExpiresAt.Equal(before) {
		t.Fatalf("fred's lease was touched: %+v (was until %s)", l, before)
	}
	if _, _, err := runWatch("--hold", "--timeout", "1s"); err == nil || !strings.Contains(err.Error(), "--ids") {
		t.Fatalf("--hold without --ids: %v", err)
	}
}

// A lease lost mid-watch (here released) ends the watch with exit 3 at the
// next renewal, without --once, and prints the cursor to resume from.
func TestWatchHoldLost(t *testing.T) {
	agent, _ := watchEnv(t)
	claimT1(t, agent, "5s")
	go func() {
		time.Sleep(500 * time.Millisecond)
		_ = agent.Do(context.Background(), "POST", "/v1/tickets/T-1/release", nil, nil)
	}()
	t0 := time.Now()
	out, errOut, err := runWatch("--ids", "T-1", "--hold", "--types", "comment.added", "--timeout", "20s")
	if exitCode(err) != exitLeaseLost || out != "T-1 lease lost: no active lease\n" || !strings.HasPrefix(errOut, "(next: --since ") || time.Since(t0) > 5*time.Second {
		t.Fatalf("got %q %q %v after %s", out, errOut, err, time.Since(t0))
	}
}

// A renewal the server never answers (a connection the network silently
// dropped) times out and is retried, instead of stalling every renewal
// behind it until the OS gives up on the connection.
func TestWatchHoldRenewalTimesOut(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		<-r.Context().Done() // never answers
	}))
	defer srv.Close()
	oldTimeout, oldRetry := holdTimeout, holdRetry
	holdTimeout, holdRetry = 100*time.Millisecond, 50*time.Millisecond
	defer func() { holdTimeout, holdRetry = oldTimeout, oldRetry }()

	h := &holder{cl: client.New(srv.URL, "tok"), ids: []string{"T-1"}, me: "agent-1", next: map[string]time.Time{"T-1": time.Now()}}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	h.run(ctx, cancel)
	if n := calls.Load(); n < 3 {
		t.Fatalf("want the hung renewal retried, got %d attempts in 2 s", n)
	}
	if err := h.failed(); err != nil {
		t.Fatalf("a timeout is not a lost lease: %v", err)
	}
}
