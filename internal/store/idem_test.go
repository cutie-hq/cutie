package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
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
	project(t, tn, "T", "Main")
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

// Admin tools open tenant DBs read-only: they can Load and Backup, never
// migrate, seed or create a file.
func TestOpenReadOnlyDB(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "w.db")
	if _, err := OpenReadOnlyDB(path); err == nil {
		t.Fatal("opened a database that does not exist")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("read-only open created the file")
	}
	db, tn := open(t, path)
	project(t, tn, "T", "Main")
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Create(&engine.CreateInput{Title: "x"}) })
	tn.Close()
	db.Close()

	ro, err := OpenReadOnlyDB(path)
	if err != nil {
		t.Fatal(err)
	}
	snap, _, err := ro.Load()
	if err != nil || len(snap.Tickets) != 1 {
		t.Fatalf("load: %v, %d tickets", err, len(snap.Tickets))
	}
	if _, err := ro.w.Exec(`INSERT INTO kv(key, value) VALUES ('x', 'y')`); err == nil {
		t.Fatal("read-only handle accepted a write")
	}
	dest := filepath.Join(dir, "backup.db")
	if err := ro.Backup(dest); err != nil {
		t.Fatalf("backup: %v", err)
	}
	ro.Close()

	// An older schema is refused rather than migrated behind the server's back.
	raw, _ := sql.Open("sqlite3", path)
	raw.Exec(`PRAGMA user_version = 1`)
	raw.Close()
	if _, err := OpenReadOnlyDB(path); err == nil {
		t.Fatal("opened a database with a stale schema")
	}
}

func TestBackupNeverClobbersExistingFile(t *testing.T) {
	dir := t.TempDir()
	db, tn := open(t, filepath.Join(dir, "w.db"))
	defer db.Close()
	defer tn.Close()
	dest := filepath.Join(dir, "precious.db")
	if err := os.WriteFile(dest, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := db.Backup(dest); err == nil {
		t.Fatal("backup over an existing file succeeded")
	}
	if b, err := os.ReadFile(dest); err != nil || string(b) != "keep me" {
		t.Fatalf("existing file damaged: %q %v", b, err)
	}
}
