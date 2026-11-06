package replica_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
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
	srv := httptest.NewServer((&api.Server{Svc: &api.Service{Ctl: ctl, Reg: reg}}).Handler())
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
	waitFor(func() bool { local = replica.LocalClient(sock, time.Minute); return local != nil && r.Cursor() >= 3 })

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
