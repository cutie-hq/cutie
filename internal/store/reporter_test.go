package store

import (
	"path/filepath"
	"testing"

	"github.com/cutie-hq/cutie/internal/engine"
)

// Migration 0011 backfills each ticket's reporter from its ticket.created
// event, so the projection matches what replay derives.
func TestReporterBackfill(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.db")
	db, tn := open(t, path)
	project(t, tn, "T", "main")
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Create(&engine.CreateInput{Title: "a"}) })
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Create(&engine.CreateInput{Title: "b"}) })
	tn.Close()
	// Back to schema 10: no reporter column (nor 0013's leases.agent, 0014's
	// agents, 0015's comments.outcome or 0016's comments.agent).
	if _, err := db.w.Exec(`ALTER TABLE comments DROP COLUMN agent; ALTER TABLE comments DROP COLUMN outcome; ALTER TABLE tickets DROP COLUMN reporter; ALTER TABLE leases DROP COLUMN agent; DROP TABLE agents; PRAGMA user_version = 10`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	db, tn = open(t, path)
	defer db.Close()
	defer tn.Close()
	var got []string
	_ = tn.Read(func(s *engine.State) error {
		for _, id := range []string{"T-1", "T-2"} {
			n, _ := s.Resolve(id)
			v, _ := s.Get(n, engine.FReporter)
			got = append(got, v.Reporter)
		}
		return nil
	})
	if got[0] != "alice" || got[1] != "alice" {
		t.Fatalf("backfilled reporters = %v", got)
	}
	var loaded string
	_ = tn.Read(func(s *engine.State) error { loaded = snapJSON(t, engine.NewState(s.Snapshot())); return nil })
	if replayed := verifyReplay(t, db); replayed != loaded {
		t.Fatalf("backfilled projection differs from replay:\n%s\nwant\n%s", loaded, replayed)
	}
}
