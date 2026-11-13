package store

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/brendanstennett/quick-ticket/internal/engine"
	"github.com/brendanstennett/quick-ticket/internal/model"
)

// verifyReplay is what `qt admin verify` checks: the loaded projections
// equal a replay of the log.
func verifyReplay(t *testing.T, db *DB) string {
	t.Helper()
	snap, _, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	loaded := snapJSON(t, engine.NewState(snap))
	rp := engine.NewReplayer()
	if err := db.AllEvents(context.Background(), rp.Apply); err != nil {
		t.Fatal(err)
	}
	if got := snapJSON(t, rp.State()); got != loaded {
		t.Fatalf("replay mismatch:\nloaded   %s\nreplayed %s", loaded, got)
	}
	comments, err := db.AllComments(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cj, _ := json.Marshal(comments)
	rj, _ := json.Marshal(rp.Comments)
	if string(cj) != string(rj) {
		t.Fatalf("comments: stored %s, replayed %s", cj, rj)
	}
	return loaded
}

// A fresh workspace starts with no projects: there is no default prefix.
func TestProjectsNoDefault(t *testing.T) {
	db, tn := open(t, filepath.Join(t.TempDir(), "w.db"))
	defer db.Close()
	defer tn.Close()
	var n int
	_ = tn.Read(func(s *engine.State) error { n = len(s.Projects()); return nil })
	if n != 0 {
		t.Fatalf("%d projects, want none", n)
	}
	_, err := tn.Do(context.Background(), alice, "", func(tx *engine.Tx) (any, error) {
		return tx.Create(&engine.CreateInput{Title: "x"})
	})
	if me, ok := err.(*model.Error); !ok || me.Code != model.CodeInvalid || me.Hint != engine.NoProjectsHint {
		t.Fatalf("create with no projects = %v", err)
	}
	verifyReplay(t, db)
}

// Several projects with cross-project edges, a deleted ticket, a renamed
// and a deleted project survive a reload and match event replay.
func TestProjectsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.db")
	db, tn := open(t, path)
	project(t, tn, "AUTH", "Auth")
	project(t, tn, "OPS", "Ops")
	project(t, tn, "TMP", "Typo")
	create := func(in engine.CreateInput) string {
		r := do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Create(&in) })
		return r.Value.(*engine.WriteResult).ID
	}
	a1 := create(engine.CreateInput{Project: "auth", Title: "token store"})
	o1 := create(engine.CreateInput{Project: "OPS", Title: "deploy", DependsOn: []string{a1}})
	a2 := create(engine.CreateInput{Project: "AUTH", Title: "session", Parent: o1, Links: []engine.LinkView{{Type: "relates", Target: o1}}})
	gone := create(engine.CreateInput{Project: "OPS", Title: "mistake"})
	if a1 != "AUTH-1" || o1 != "OPS-1" || a2 != "AUTH-2" || gone != "OPS-2" {
		t.Fatalf("ids = %s %s %s %s", a1, o1, a2, gone)
	}
	do(t, tn, "", func(tx *engine.Tx) (any, error) {
		n, err := tx.Resolve(gone)
		if err != nil {
			return nil, err
		}
		v := uint64(1)
		return tx.Delete(n, &v)
	})
	// An unused project's prefix can change (twice here), then it can go.
	first, plat, name := "PLATFORM", "PLAT", "Platform"
	do(t, tn, "", func(tx *engine.Tx) (any, error) {
		return tx.UpdateProject("tmp", &engine.ProjectPatch{Prefix: &first, Name: &name})
	})
	if _, err := tn.Do(context.Background(), alice, "", func(tx *engine.Tx) (any, error) {
		return tx.UpdateProject("TMP", &engine.ProjectPatch{Prefix: &plat})
	}); err == nil {
		t.Fatal("renamed a prefix that no longer exists")
	}
	do(t, tn, "", func(tx *engine.Tx) (any, error) {
		return tx.UpdateProject("PLATFORM", &engine.ProjectPatch{Prefix: &plat})
	})
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return nil, tx.DeleteProject("PLAT") })

	var before string
	_ = tn.Read(func(s *engine.State) error { before = snapJSON(t, s); return nil })
	tn.Close()
	db.Close()

	db, tn = open(t, path)
	defer db.Close()
	defer tn.Close()
	var after string
	_ = tn.Read(func(s *engine.State) error { after = snapJSON(t, s); return nil })
	if before != after {
		t.Fatalf("reload mismatch:\n%s\n%s", before, after)
	}
	if got := verifyReplay(t, db); got != before {
		t.Fatalf("replay differs from memory:\n%s\n%s", before, got)
	}
	// OPS-2 stays issued: the next OPS ticket is OPS-3, and the deleted id
	// still reads back in the log.
	if id := create(engine.CreateInput{Project: "OPS", Title: "next"}); id != "OPS-3" {
		t.Fatalf("next OPS id = %s, want OPS-3", id)
	}
	evs, _ := db.EventsSince(context.Background(), 0, 100)
	found := false
	for _, e := range evs {
		found = found || (e.Type == model.EvTicketDeleted && e.ID == "OPS-2")
	}
	if !found {
		t.Fatal("ticket.deleted OPS-2 lost its id")
	}
}

// Two renames that swap prefixes in one group commit must not trip
// UNIQUE(prefix) halfway through writing them.
func TestProjectsPrefixSwapInOneCommit(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := db.Commit(ctx, &engine.Batch{Projects: []model.Project{
		{ID: 1, Name: "a", Prefix: "A", NextNum: 1}, {ID: 2, Name: "b", Prefix: "B", NextNum: 1},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := db.Commit(ctx, &engine.Batch{Projects: []model.Project{
		{ID: 1, Name: "a", Prefix: "B", NextNum: 1}, {ID: 2, Name: "b", Prefix: "A", NextNum: 1},
	}}); err != nil {
		t.Fatalf("swap: %v", err)
	}
	snap, _, err := db.Load()
	if err != nil || len(snap.Projects) != 2 || snap.Projects[0].Prefix != "B" || snap.Projects[1].Prefix != "A" {
		t.Fatalf("after swap: %+v %v", snap.Projects, err)
	}
}
