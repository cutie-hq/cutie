package tenant

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/model"
)

var actor = model.Actor{Name: "a", Scope: model.ScopeWrite}

func create(t *testing.T, h *Handle, title string) error {
	t.Helper()
	_, err := h.Tenant.Do(context.Background(), actor, "", func(tx *engine.Tx) (any, error) {
		return tx.Create(&engine.CreateInput{Title: title})
	})
	return err
}

// addProject creates the workspace's project: there is no default.
func addProject(t *testing.T, h *Handle) {
	t.Helper()
	admin := model.Actor{Name: "root", Scope: model.ScopeAdmin}
	if _, err := h.Tenant.Do(context.Background(), admin, "", func(tx *engine.Tx) (any, error) {
		return tx.CreateProject(&engine.ProjectInput{Prefix: "T", Name: "T"})
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPoisonedTenantReloads(t *testing.T) {
	r, err := NewRegistry(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	ctx := context.Background()
	h, err := r.Get(ctx, "ws")
	if err != nil {
		t.Fatal(err)
	}
	addProject(t, h)
	if err := create(t, h, "kept"); err != nil {
		t.Fatal(err)
	}
	hub := h.Hub

	// Break the store underneath the writer: the next commit fails.
	h.DB.Close()
	if err := create(t, h, "lost"); !engine.IsUnavailable(err) {
		t.Fatalf("want unavailable, got %v", err)
	}
	if !h.Tenant.Poisoned() {
		t.Fatal("tenant should be poisoned")
	}

	h2, err := r.Get(ctx, "ws")
	if err != nil {
		t.Fatal(err)
	}
	if h2 == h || h2.Hub != hub {
		t.Fatal("expected a fresh tenant sharing the old hub")
	}
	var count uint64
	_ = h2.Tenant.Read(func(s *engine.State) error { count = s.Count(); return nil })
	if count != 1 {
		t.Fatalf("reloaded state has %d tickets, want 1 (the failed write must not survive)", count)
	}
	if err := create(t, h2, "after"); err != nil {
		t.Fatalf("write after reload: %v", err)
	}
}

func TestIdleEviction(t *testing.T) {
	r, err := NewRegistry(t.TempDir(), Options{IdleTTL: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	h, _ := r.Get(context.Background(), "ws")
	h.Hub.Watching(1)
	time.Sleep(50 * time.Millisecond) // past the TTL on Windows' coarse clock too
	r.evictIdle()
	if r.Open() != 1 {
		t.Fatal("workspace with an active watcher was evicted")
	}
	h.Hub.Watching(-1)
	r.evictIdle()
	if r.Open() != 0 {
		t.Fatal("idle workspace not evicted")
	}
	h2, err := r.Get(context.Background(), "ws")
	if err != nil || h2 == h {
		t.Fatalf("reopen after eviction: %v", err)
	}
}

// A long-poll waiting on a workspace that is evicted mid-wait must wake up
// (so the client re-polls the reopened workspace) instead of sleeping on
// an orphaned hub until its wait expires.
func TestEvictionWakesLongPoll(t *testing.T) {
	r, err := NewRegistry(t.TempDir(), Options{IdleTTL: time.Nanosecond})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	ctx := context.Background()
	h, err := r.Get(ctx, "ws")
	if err != nil {
		t.Fatal(err)
	}
	addProject(t, h)
	if err := create(t, h, "one"); err != nil {
		t.Fatal(err)
	}
	woke := make(chan error, 1)
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	go func() { woke <- h.Hub.Wait(wctx, h.Hub.Last()) }()
	time.Sleep(20 * time.Millisecond)

	r.evictIdle()
	h2, err := r.Get(ctx, "ws")
	if err != nil {
		t.Fatal(err)
	}
	if err := create(t, h2, "two"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-woke:
	case <-time.After(2 * time.Second):
		t.Fatal("waiter on the evicted workspace's hub never woke")
	}
}

// Options.Path serves exactly the files it names: a local daemon's one
// cutie.db, with no tenants/ directory, and not_found for any other id.
func TestRegistryPath(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "cutie.db")
	r, err := NewRegistry(dir, Options{Path: func(id string) string {
		if id == "local" {
			return db
		}
		return ""
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	h, err := r.Get(context.Background(), "local")
	if err != nil {
		t.Fatal(err)
	}
	addProject(t, h)
	if _, err := os.Stat(db); err != nil {
		t.Fatalf("cutie.db: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "tenants")); !os.IsNotExist(err) {
		t.Fatalf("tenants/ should not exist: %v", err)
	}
	if _, err := r.Get(context.Background(), "ws_other"); !IsNotFound(err) {
		t.Fatalf("other id: want not_found, got %v", err)
	}
}
