package store

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/brendanstennett/quick-ticket/internal/engine"
)

// With a tiny in-memory cap, keys evicted from memory still replay from
// disk instead of re-running the command.
func TestIdempotencyEvictedKeysReplayFromDisk(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	snap, _, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	tn := engine.Open("w", engine.NewState(snap), db, engine.Options{IdemCap: 2})
	defer tn.Close()
	create := func(tx *engine.Tx) (any, error) { return tx.Create(&engine.CreateInput{Title: "x"}) }
	for i := range 5 {
		do(t, tn, fmt.Sprint("k", i), create)
	}
	r := do(t, tn, "k0", create) // long evicted from memory
	if r.Replay == nil || string(r.Replay) != `{"id":"T-1","version":1}` {
		t.Fatalf("evicted key not replayed from disk: %+v", r)
	}
	var count uint64
	_ = tn.Read(func(s *engine.State) error { count = s.Count(); return nil })
	if count != 5 {
		t.Fatalf("count = %d, want 5", count)
	}
	if _, ok, _ := db.LookupIdem(context.Background(), "alice\x00nope"); ok {
		t.Fatal("lookup of unknown key succeeded")
	}
}
