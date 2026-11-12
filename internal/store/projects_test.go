package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/engine"
	"github.com/brendanstennett/quick-ticket/internal/model"
)

// legacyDB writes a schema-3 database as qt wrote it before projects: ids
// T-n from the internal number, no project events. withTickets adds T-1..T-3
// (T-2 depends on T-1, T-3 deleted, a comment on T-1, T-1 done).
func legacyDB(t *testing.T, path string, withTickets bool) {
	t.Helper()
	raw, err := sql.Open("sqlite3", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for _, f := range []string{"0001_init.sql", "0002_idempotency_at.sql", "0003_lease_renewed_at.sql"} {
		body, err := migrations.ReadFile("migrations/" + f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := raw.Exec(string(body)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	snap := engine.NewSnapshot()
	if err := writeStatuses(raw, snap.Statuses); err != nil {
		t.Fatal(err)
	}
	set, _ := json.Marshal(snap.Settings)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := raw.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO kv(key, value) VALUES ('settings', ?), ('last_seq', ?), ('next_comment_id', ?)`,
		string(set), map[bool]string{true: "6", false: "0"}[withTickets], map[bool]string{true: "2", false: "1"}[withTickets])
	if withTickets {
		ts := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC).UnixNano()
		ev := func(seq int, typ string, ticket int, payload string) {
			exec(`INSERT INTO events(seq, ts, actor, type, ticket, payload) VALUES (?, ?, 'alice', ?, ?, ?)`, seq, ts+int64(seq), typ, ticket, payload)
		}
		ev(1, "ticket.created", 1, `{"priority":2,"status":"todo","status_id":2,"title":"A","version":1}`)
		ev(2, "ticket.created", 2, `{"depends_on":["T-1"],"priority":2,"status":"todo","status_id":2,"title":"B","version":1}`)
		ev(3, "ticket.created", 3, `{"priority":2,"status":"todo","status_id":2,"title":"C","version":1}`)
		ev(4, "ticket.deleted", 3, `{"version":1}`)
		ev(5, "comment.added", 1, `{"body":"hi","comment":1}`)
		ev(6, "ticket.updated", 1, `{"status":"done","status_id":5,"version":2}`)
		row := `INSERT INTO tickets(n, title, body, status_id, assignee, priority, labels, parent, depends_on, links, meta, version, created_seq, updated_seq, created_at, updated_at)
			VALUES (?, ?, '', ?, '', 2, '[]', 0, ?, '[]', NULL, ?, ?, ?, ?, ?)`
		exec(row, 1, "A", 5, "[]", 2, 1, 6, ts+1, ts+6)
		exec(row, 2, "B", 2, "[1]", 1, 2, 2, ts+2, ts+2)
		exec(`INSERT INTO comments(id, n, author, body, seq, created_at) VALUES (1, 1, 'alice', 'hi', 5, ?)`, ts+5)
	}
	exec(`PRAGMA user_version = 3`)
}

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

// A workspace that issued T-n ids before projects keeps every id: migration
// 0004 makes them project 1 (prefix T, LegacyProjectName), numbered as
// before, and replay recreates the same project from the log alone.
func TestProjectsMigrationKeepsIDs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.db")
	legacyDB(t, path, true)
	db, tn := open(t, path)
	defer db.Close()
	defer tn.Close()

	var ps []engine.ProjectView
	var issued uint32
	_ = tn.Read(func(s *engine.State) error {
		ps = s.Projects()
		issued = s.Snapshot().Projects[0].NextNum
		return nil
	})
	if len(ps) != 1 || ps[0] != (engine.ProjectView{ID: 1, Prefix: "T", Name: engine.LegacyProjectName}) || issued != 4 {
		t.Fatalf("projects = %+v, next %d; want project 1 T %q, next 4", ps, issued, engine.LegacyProjectName)
	}
	evs, err := db.EventsSince(context.Background(), 0, 10)
	if err != nil || len(evs) != 6 || evs[3].ID != "T-3" || evs[3].Type != model.EvTicketDeleted {
		t.Fatalf("event ids not backfilled: %+v %v", evs, err)
	}
	verifyReplay(t, db)

	var v engine.View
	_ = tn.Read(func(s *engine.State) error {
		n, err := s.Resolve("t-2")
		if err != nil {
			t.Fatal(err)
		}
		v, err = s.Get(n, engine.AllFields)
		return err
	})
	if v.ID != "T-2" || len(v.DependsOn) != 1 || v.DependsOn[0] != "T-1" {
		t.Fatalf("T-2 after migration = %+v", v)
	}
	// Numbers carry on past the deleted T-3, on the same project.
	r := do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Create(&engine.CreateInput{Title: "D"}) })
	if id := r.Value.(*engine.WriteResult).ID; id != "T-4" {
		t.Fatalf("next id = %s, want T-4", id)
	}
	verifyReplay(t, db)
}

// A workspace that never issued an id, and a fresh one, start with no
// projects: there is no default prefix.
func TestProjectsNoDefault(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, "legacy.db")
	legacyDB(t, legacy, false)
	for _, path := range []string{legacy, filepath.Join(dir, "fresh.db")} {
		db, tn := open(t, path)
		var n int
		_ = tn.Read(func(s *engine.State) error { n = len(s.Projects()); return nil })
		if n != 0 {
			t.Fatalf("%s: %d projects, want none", filepath.Base(path), n)
		}
		_, err := tn.Do(context.Background(), alice, "", func(tx *engine.Tx) (any, error) {
			return tx.Create(&engine.CreateInput{Title: "x"})
		})
		if me, ok := err.(*model.Error); !ok || me.Code != model.CodeInvalid || me.Hint != engine.NoProjectsHint {
			t.Fatalf("%s: create with no projects = %v", filepath.Base(path), err)
		}
		verifyReplay(t, db)
		tn.Close()
		db.Close()
	}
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
