package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/api"
	"github.com/brendanstennett/quick-ticket/internal/client"
	"github.com/brendanstennett/quick-ticket/internal/control"
	"github.com/brendanstennett/quick-ticket/internal/engine"
	"github.com/brendanstennett/quick-ticket/internal/model"
	"github.com/brendanstennett/quick-ticket/internal/tenant"
)

// watchEnv is a workspace with project T (seq 1) and ticket T-1 (seq 2),
// and two principals: agent-1 (the token qt runs with) and fred.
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
	svc := &api.Service{Ctl: ctl, Reg: reg}
	a := model.Actor{Workspace: w.ID, Name: "root", Scope: model.ScopeAdmin}
	if _, err := svc.Write(context.Background(), a, model.ScopeAdmin, "", func(tx *engine.Tx) (any, error) {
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
	comment(t, agent, "mine")                                  // seq 3
	comment(t, fred, "please also\n\nhandle   the retry case") // seq 4
	comment(t, fred, "+1")                                     // seq 5
	out, errOut, err := runWatch("--since", "2", "--types", "comment.added", "--exclude-actor", "me", "--once", "--timeout", "5s")
	if err != nil || out != "T-1 fred commented: please also handle the retry case\n" || errOut != "(next: --since 4)\n" {
		t.Fatalf("got %q %q %v", out, errOut, err)
	}
	// Resuming from it delivers the next one.
	out, errOut, err = runWatch("--since", "4", "--types", "comment.added", "--exclude-actor", "me", "--once", "--timeout", "5s")
	if err != nil || out != "T-1 fred commented: +1\n" || errOut != "(next: --since 5)\n" {
		t.Fatalf("resume: got %q %q %v", out, errOut, err)
	}
	// --json is the raw event.
	asJSON = true
	defer func() { asJSON = false }()
	out, _, err = runWatch("--since", "4", "--once", "--timeout", "5s")
	var e client.Event
	if err != nil || json.Unmarshal([]byte(out), &e) != nil || e.Seq != 5 || e.Actor != "fred" {
		t.Fatalf("json: %q %v", out, err)
	}
}

// --timeout with nothing matching exits cleanly with an empty stdout and
// the stream position, here the cursor at connect.
func TestWatchTimeout(t *testing.T) {
	agent, _ := watchEnv(t)
	comment(t, agent, "mine") // seq 3
	t0 := time.Now()
	out, errOut, err := runWatch("--types", "comment.added", "--exclude-actor", "me", "--once", "--timeout", "300ms")
	if err != nil || out != "" || errOut != "(next: --since 3)\n" || time.Since(t0) > 3*time.Second {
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
	tgt = &target{url: srv.URL, token: "qt_x"}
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
