package replica_test

import (
	"context"
	"encoding/json"
	"github.com/brendanstennett/quick-ticket/internal/engine"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/api"
	"github.com/brendanstennett/quick-ticket/internal/client"
	"github.com/brendanstennett/quick-ticket/internal/control"
	"github.com/brendanstennett/quick-ticket/internal/model"
	"github.com/brendanstennett/quick-ticket/internal/replica"
	"github.com/brendanstennett/quick-ticket/internal/tenant"
)

func TestReplicaTracksDerivedState(t *testing.T) {
	dir := t.TempDir()
	ctl, _ := control.Open(filepath.Join(dir, "system.db"))
	defer ctl.Close()
	reg, _ := tenant.NewRegistry(dir, tenant.Options{})
	defer reg.Close()
	w, _ := ctl.CreateWorkspace("acme")
	tok, _, _ := ctl.CreateToken(w.ID, "dev", model.ScopeWrite)
	svc := &api.Service{Ctl: ctl, Reg: reg}
	addProject(t, svc, w.ID, "T")
	srv := httptest.NewServer((&api.Server{Svc: svc}).Handler())
	defer srv.Close()
	c := client.New(srv.URL, tok)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(c.Do(ctx, "POST", "/v1/batch", json.RawMessage(`{"ops":[
		{"op":"create","ref":"$a","title":"A"},
		{"op":"create","ref":"$b","title":"B","depends_on":["$a"]},
		{"op":"comment","id":"$b","body":"hi"}]}`), nil))

	cache := filepath.Join(dir, "cache", "r.jsonl")
	sock := filepath.Join(dir, "r.sock")
	r, err := replica.Open(c, cache, slog.Default())
	must(err)
	go r.Run(ctx)
	go r.Serve(ctx, sock)

	waitFor := func(cond func() bool) {
		t.Helper()
		for i := 0; i < 200; i++ {
			if cond() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("timed out")
	}
	var local *client.Client
	waitFor(func() bool { local = replica.LocalClient(sock, time.Minute); return local != nil && r.Cursor() >= 4 })

	b, err := local.Get(ctx, "T-2", "all")
	must(err)
	if b.Ready || len(b.BlockedBy) != 1 {
		t.Fatalf("B should be blocked locally: %+v", b)
	}
	// Completing A on the server makes B ready locally, with no event for B.
	_, err = c.Complete(ctx, "T-1", "")
	must(err)
	waitFor(func() bool {
		b, err := local.Get(ctx, "T-2", "")
		return err == nil && b.Ready
	})

	// Restart from the on-disk cache: state comes back without refetching.
	cancel()
	r2, err := replica.Open(c, cache, slog.Default())
	must(err)
	if r2.Cursor() != r.Cursor() {
		t.Fatalf("cache restore cursor %d, want %d", r2.Cursor(), r.Cursor())
	}
}

// A crash mid-append leaves a torn last line. Reopening must cut it off so
// new events land on a clean line and survive the next restart.
func TestReplicaCacheTornTail(t *testing.T) {
	dir := t.TempDir()
	cache := filepath.Join(dir, "r.jsonl")
	good := `{"seq":1,"ts":"2026-11-06T00:00:00Z","actor":"a","type":"project.created","data":{"id":1,"name":"Main","prefix":"T"}}` + "\n" +
		`{"seq":2,"ts":"2026-11-06T00:00:00Z","actor":"a","type":"ticket.created","id":"T-1","data":{"title":"A","status":"todo","status_id":2,"priority":2,"version":1}}` + "\n"
	if err := os.WriteFile(cache, []byte(good+`{"seq":3,"ts":"2026-11-0`), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := replica.Open(nil, cache, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	if r.Cursor() != 2 {
		t.Fatalf("cursor = %d, want 2", r.Cursor())
	}
	b, _ := os.ReadFile(cache)
	if string(b) != good {
		t.Fatalf("torn tail not truncated: %q", b)
	}
}

// The local API refuses a query it would partly drop, like the server (T-51).
func TestReplicaMalformedQuery(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "r.jsonl")
	ev := `{"seq":1,"ts":"2026-11-06T00:00:00Z","actor":"a","type":"project.created","data":{"id":1,"name":"Main","prefix":"T"}}` + "\n" +
		`{"seq":2,"ts":"2026-11-06T00:00:00Z","actor":"a","type":"ticket.created","id":"T-1","data":{"title":"A","status":"todo","status_id":2,"priority":2,"version":1}}` + "\n"
	if err := os.WriteFile(cache, []byte(ev), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := replica.Open(nil, cache, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int{
		"/v1/tickets?status=todo":     200,
		"/v1/tickets?status=todo%":    400,
		"/v1/tickets?status=todo;x=1": 400,
		"/v1/tickets/T-1?fields=all%": 400,
	} {
		rec := httptest.NewRecorder()
		r.Handler().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != want {
			t.Errorf("%s: got %d %s, want %d", path, rec.Code, rec.Body, want)
		}
	}
}

// When the server's history changes under the replica (restored from a
// backup), the replica discards its cache and rebuilds instead of serving
// the old history's tickets under reused ids.
func TestReplicaResyncsAfterHistoryReset(t *testing.T) {
	dir := t.TempDir()
	serve := func(name string, titles ...string) (*httptest.Server, string) {
		d := filepath.Join(dir, name)
		ctl, _ := control.Open(filepath.Join(d + "-system.db"))
		reg, _ := tenant.NewRegistry(d, tenant.Options{})
		w, _ := ctl.CreateWorkspace("acme")
		tok, _, _ := ctl.CreateToken(w.ID, "dev", model.ScopeWrite)
		svc := &api.Service{Ctl: ctl, Reg: reg}
		addProject(t, svc, w.ID, "T")
		srv := httptest.NewServer((&api.Server{Svc: svc}).Handler())
		t.Cleanup(func() { srv.Close(); reg.Close(); ctl.Close() })
		c := client.New(srv.URL, tok)
		for _, title := range titles {
			if _, err := c.Create(context.Background(), map[string]any{"title": title}); err != nil {
				t.Fatal(err)
			}
		}
		return srv, tok
	}
	old, oldTok := serve("old", "old-1", "old-2", "old-3")
	// The "restored" server has a different history that already runs
	// past the replica's cursor, so only the timestamp check can tell.
	restored, newTok := serve("new", "new-1", "new-2", "new-3", "new-4")

	cache := filepath.Join(dir, "r.jsonl")
	c := client.New(old.URL, oldTok)
	run := func(want uint64) *replica.Replica {
		t.Helper()
		r, err := replica.Open(c, cache, slog.Default())
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()
		for i := 0; r.Cursor() != want; i++ {
			if i > 300 {
				t.Fatalf("replica cursor %d, want %d", r.Cursor(), want)
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		return r
	}
	run(6) // two members joining, project.created + 3 tickets
	c.BaseURL, c.Token = restored.URL, newTok
	r := run(7)
	rec := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/v1/tickets/T-1", nil))
	var v struct{ Title string }
	json.Unmarshal(rec.Body.Bytes(), &v)
	if v.Title != "new-1" {
		t.Fatalf("T-1 is %q after the reset, want new-1 (stale cache served)", v.Title)
	}
}

// addProject creates a project in workspace ws: there is no default, so a
// test names its own.
func addProject(t *testing.T, svc *api.Service, ws, prefix string) {
	t.Helper()
	a := model.Actor{Workspace: ws, Name: "root", Scope: model.ScopeAdmin}
	if _, err := svc.Write(context.Background(), a, model.ScopeAdmin, "", func(tx *engine.Tx) (any, error) {
		return tx.CreateProject(&engine.ProjectInput{Prefix: prefix, Name: prefix})
	}); err != nil {
		t.Fatal(err)
	}
}

// The replica replays a feed that carries ids only, across projects.
func TestReplicaAcrossProjects(t *testing.T) {
	dir := t.TempDir()
	ctl, _ := control.Open(filepath.Join(dir, "system.db"))
	defer ctl.Close()
	reg, _ := tenant.NewRegistry(dir, tenant.Options{})
	defer reg.Close()
	w, _ := ctl.CreateWorkspace("acme")
	tok, _, _ := ctl.CreateToken(w.ID, "dev", model.ScopeWrite)
	svc := &api.Service{Ctl: ctl, Reg: reg}
	addProject(t, svc, w.ID, "AUTH")
	addProject(t, svc, w.ID, "OPS")
	srv := httptest.NewServer((&api.Server{Svc: svc}).Handler())
	defer srv.Close()
	c := client.New(srv.URL, tok)
	ctx := context.Background()
	if err := c.Do(ctx, "POST", "/v1/batch", json.RawMessage(`{"ops":[
		{"op":"create","ref":"$a","project":"AUTH","title":"A"},
		{"op":"create","ref":"$o","project":"OPS","title":"O","depends_on":["$a"]},
		{"op":"create","project":"OPS","title":"O2","parent":"$o"}]}`), nil); err != nil {
		t.Fatal(err)
	}
	r, err := replica.Open(c, filepath.Join(dir, "r.jsonl"), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- r.Run(rctx) }()
	for i := 0; r.Cursor() < 5; i++ {
		if i > 300 {
			t.Fatalf("replica cursor %d", r.Cursor())
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	rec := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/v1/tickets/ops-1?fields=all", nil))
	var v struct {
		ID        string   `json:"id"`
		BlockedBy []string `json:"blocked_by"`
		Children  []string `json:"children"`
	}
	json.Unmarshal(rec.Body.Bytes(), &v)
	if v.ID != "OPS-1" || len(v.BlockedBy) != 1 || v.BlockedBy[0] != "AUTH-1" || len(v.Children) != 1 || v.Children[0] != "OPS-2" {
		t.Fatalf("replica OPS-1 = %s", rec.Body.String())
	}
}
