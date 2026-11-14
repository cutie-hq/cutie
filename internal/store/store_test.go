package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/engine"
	"github.com/brendanstennett/quick-ticket/internal/model"
)

var alice = model.Actor{Name: "alice", Scope: model.ScopeAdmin}

func open(t *testing.T, path string) (*DB, *engine.Tenant) {
	t.Helper()
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	snap, idem, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	return db, engine.Open("w", engine.NewState(snap), db, engine.Options{Idem: idem})
}

// project creates a project; tests name theirs (there is no default).
func project(t *testing.T, tn *engine.Tenant, prefix, name string) {
	t.Helper()
	do(t, tn, "", func(tx *engine.Tx) (any, error) {
		return tx.CreateProject(&engine.ProjectInput{Prefix: prefix, Name: name})
	})
}

// num is a ticket's number from its id; in a single-project test it is also
// the internal number.
func num(id string) uint32 {
	_, n, _ := model.SplitID(id)
	return n
}

func do(t *testing.T, tn *engine.Tenant, key string, fn func(tx *engine.Tx) (any, error)) engine.Result {
	t.Helper()
	r, err := tn.Do(context.Background(), alice, key, fn)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func snapJSON(t *testing.T, s *engine.State) string {
	b, err := json.Marshal(s.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRoundTripAndReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.db")
	db, tn := open(t, path)
	project(t, tn, "T", "Main")

	var ops []engine.BatchOp
	if err := json.Unmarshal([]byte(`[
		{"op":"create","ref":"$e","title":"Epic","labels":["area:auth"]},
		{"op":"create","ref":"$a","parent":"$e","title":"Token store","body":"rotate keys nightly","meta":{"k":1}},
		{"op":"create","ref":"$b","parent":"$e","title":"Session API","depends_on":["$a"],"links":[{"type":"relates","id":"$e"}]},
		{"op":"comment","id":"$b","body":"careful with expiry"}
	]`), &ops); err != nil {
		t.Fatal(err)
	}
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Batch(ops) })
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Claim(&engine.ClaimInput{TTL: time.Hour}) })
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Heartbeat(2) })
	do(t, tn, "k", func(tx *engine.Tx) (any, error) { return tx.Complete(2, nil) })
	on := true
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.UpdateSettings(&engine.SettingsInput{StrictLabels: &on}) })
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.CreateLabels([]string{"type:bug"}) })
	do(t, tn, "", func(tx *engine.Tx) (any, error) {
		return tx.SetStatuses([]engine.StatusInput{
			{Name: "backlog", Category: "todo"}, {Name: "todo", Category: "todo", Position: 1},
			{Name: "in_progress", Category: "active"}, {Name: "in_review", Category: "active", Position: 1},
			{Name: "in_qa", Category: "active", Position: 2, SatisfiesDeps: true},
			{Name: "done", Category: "done"}, {Name: "cancelled", Category: "cancelled"},
		})
	})
	nilMeta := json.RawMessage("null")
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Update(2, &engine.UpdateInput{Meta: nilMeta}) })
	last := do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Claim(&engine.ClaimInput{}) })
	held := num(last.Value.(*engine.ClaimResult).Ticket.ID)
	// A renewed lease that is still held: renewed_at must round-trip and replay.
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Heartbeat(held) })

	var before string
	_ = tn.Read(func(s *engine.State) error { before = snapJSON(t, s); return nil })
	tn.Close()
	db.Close()

	// Reload from projections.
	db, tn = open(t, path)
	defer db.Close()
	defer tn.Close()
	var after string
	_ = tn.Read(func(s *engine.State) error { after = snapJSON(t, s); return nil })
	if before != after {
		t.Fatalf("reload mismatch:\n%s\n%s", before, after)
	}

	// Idempotency survives restart.
	r := do(t, tn, "k", func(tx *engine.Tx) (any, error) { return tx.Complete(2, nil) })
	if r.Replay == nil {
		t.Fatal("idempotent replay lost across restart")
	}

	// Replay from events reproduces the same state and comments.
	rp := engine.NewReplayer()
	if err := db.AllEvents(context.Background(), rp.Apply); err != nil {
		t.Fatal(err)
	}
	if got := snapJSON(t, rp.State()); got != before {
		t.Fatalf("replay mismatch:\n%s\n%s", before, got)
	}
	comments, err := db.AllComments(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cj, _ := json.Marshal(comments)
	rj, _ := json.Marshal(rp.Comments)
	if string(cj) != string(rj) || len(comments) != 1 {
		t.Fatalf("comments mismatch: %s vs %s", cj, rj)
	}

	// Full-text search.
	hits, err := db.Search(context.Background(), "rotat* nightly")
	if err != nil {
		t.Fatal(err)
	}
	if !hits.Contains(2) || hits.GetCardinality() != 1 {
		t.Fatalf("search hits = %v", hits.ToArray())
	}
	if _, err := db.Search(context.Background(), `"OR NEAR(`); err != nil {
		t.Fatalf("hostile query should be quoted, got %v", err)
	}
	// Comments are searchable, and words AND across the whole ticket: a
	// title word with a comment word finds it, as prefixes too. A word with
	// nothing to index ("—") is ignored, not a match for nothing.
	for _, q := range []string{"expiry", "session expiry", "sess* expir*", "session — expiry"} {
		if hits, err := db.Search(context.Background(), q); err != nil || hits.GetCardinality() != 1 || !hits.Contains(3) {
			t.Fatalf("search %q = %v, %v", q, hits.ToArray(), err)
		}
	}
	ftsIntact(t, db)
	evs, err := db.EventsSince(context.Background(), 3, 2)
	if err != nil || len(evs) != 2 || evs[0].Seq != 4 {
		t.Fatalf("EventsSince = %+v, %v", evs, err)
	}
}

// A heartbeat after a restart (state loaded from the leases
// table, not the log) still renews by the lease's own length.
func TestHeartbeatKeepsLeaseLengthAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.db")
	db, tn := open(t, path)
	project(t, tn, "T", "Main")
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Create(&engine.CreateInput{Title: "A"}) })
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Claim(&engine.ClaimInput{TTL: 40 * time.Minute}) })
	tn.Close()
	db.Close()

	db, tn = open(t, path)
	defer db.Close()
	defer tn.Close()
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Heartbeat(1) })
	_ = tn.Read(func(s *engine.State) error {
		l := s.Snapshot().Leases[1]
		if got := l.ExpiresAt.Sub(l.RenewedAt); got != 40*time.Minute {
			t.Fatalf("lease length after restart = %v, want 40m (%+v)", got, l)
		}
		return nil
	})
}

func BenchmarkCommit(b *testing.B) {
	db, err := Open(filepath.Join(b.TempDir(), "b.db"))
	if err != nil {
		b.Fatal(err)
	}
	snap, _, _ := db.Load()
	tn := engine.Open("b", engine.NewState(snap), db, engine.Options{})
	defer tn.Close()
	if _, err := tn.Do(context.Background(), alice, "", func(tx *engine.Tx) (any, error) {
		return tx.CreateProject(&engine.ProjectInput{Prefix: "B", Name: "bench"})
	}); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetParallelism(16)
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_, err := tn.Do(context.Background(), alice, "", func(tx *engine.Tx) (any, error) {
				return tx.Create(&engine.CreateInput{Title: "bench"})
			})
			if err != nil {
				b.Error(err)
				return
			}
		}
	})
}

// Deleting a ticket and comments survives a reload, matches event replay
// (what `qt admin verify` checks), drops the FTS row and never reuses ids.
func TestDeleteRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.db")
	db, tn := open(t, path)
	project(t, tn, "T", "Main")
	create := func(in engine.CreateInput) uint32 {
		r := do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Create(&in) })
		return num(r.Value.(*engine.WriteResult).ID)
	}
	comment := func(n uint32, body string) uint64 {
		r := do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Comment(n, body) })
		return r.Value.(*engine.CommentResult).Comment
	}
	y := create(engine.CreateInput{Title: "keeper"})
	x := create(engine.CreateInput{Title: "zebra crossing", Body: "stripes", Links: []engine.LinkView{{Type: "relates", Target: model.FormatID("T", y)}}})
	do(t, tn, "", func(tx *engine.Tx) (any, error) {
		return tx.Update(y, &engine.UpdateInput{Links: &[]engine.LinkView{{Type: "relates", Target: model.FormatID("T", x)}}})
	})
	comment(x, "goes with x")
	keep := comment(y, "stays")
	drop := comment(y, "dropped")
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.DeleteComment(y, drop) })
	// Added and deleted in one command (so one group commit): no row left.
	do(t, tn, "", func(tx *engine.Tx) (any, error) {
		c, err := tx.Comment(y, "fleeting")
		if err != nil {
			return nil, err
		}
		return tx.DeleteComment(y, c.Comment)
	})
	v := uint64(1)
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Delete(x, &v) })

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
	rp := engine.NewReplayer()
	if err := db.AllEvents(context.Background(), rp.Apply); err != nil {
		t.Fatal(err)
	}
	if got := snapJSON(t, rp.State()); got != before {
		t.Fatalf("replay mismatch:\n%s\n%s", before, got)
	}
	comments, err := db.AllComments(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cj, _ := json.Marshal(comments)
	rj, _ := json.Marshal(rp.Comments)
	if string(cj) != string(rj) || len(comments) != 1 || comments[0].ID != keep {
		t.Fatalf("comments: stored %s, replayed %s", cj, rj)
	}
	// Deleted comments, and a deleted ticket's, leave the index.
	for _, q := range []string{"zebra", "goes", "dropped", "fleeting"} {
		hits, err := db.Search(context.Background(), q)
		if err != nil || !hits.IsEmpty() {
			t.Fatalf("%q still searchable after delete: %v %v", q, hits.ToArray(), err)
		}
	}
	if hits, err := db.Search(context.Background(), "stays"); err != nil || !hits.Contains(y) || hits.GetCardinality() != 1 {
		t.Fatalf("kept comment: %v %v", hits.ToArray(), err)
	}
	ftsIntact(t, db)
	// x was the newest ticket; after a reload its id is still not reused,
	// and comment ids keep counting.
	if n := create(engine.CreateInput{Title: "next"}); n != x+1 {
		t.Fatalf("next ticket = T-%d, want T-%d", n, x+1)
	}
	if c := comment(y, "after reload"); c <= drop+1 {
		t.Fatalf("comment id %d reused", c)
	}
	// The comment index was loaded with authors: another write principal
	// is still refused the kept comment, and its author (on a write token)
	// deletes it.
	delAs := func(name string) error {
		_, err := tn.Do(context.Background(), model.Actor{Name: name, Scope: model.ScopeWrite}, "", func(tx *engine.Tx) (any, error) {
			return tx.DeleteComment(y, keep)
		})
		return err
	}
	if err := delAs("bob"); err == nil || err.(*model.Error).Code != model.CodeForbidden {
		t.Fatalf("other author after reload: %v", err)
	}
	if err := delAs(alice.Name); err != nil {
		t.Fatalf("author after reload: %v", err)
	}
}

// ftsIntact runs FTS5's integrity check on both indexes, against their
// content tables.
func ftsIntact(t *testing.T, db *DB) {
	t.Helper()
	for _, tbl := range []string{"tickets_fts", "comments_fts"} {
		if _, err := db.w.Exec(`INSERT INTO ` + tbl + `(` + tbl + `, rank) VALUES ('integrity-check', 1)`); err != nil {
			t.Fatalf("%s: %v", tbl, err)
		}
	}
}

// Migration 0005 indexes the comments a workspace already has.
func TestCommentIndexBackfill(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.db")
	db, tn := open(t, path)
	project(t, tn, "T", "Main")
	r := do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Create(&engine.CreateInput{Title: "old"}) })
	n := num(r.Value.(*engine.WriteResult).ID)
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Comment(n, "walrus sighting") })
	tn.Close()
	// Back to a pre-T-40 database: no comment index, schema 4.
	if _, err := db.w.Exec(`DROP TABLE comments_fts; DROP TRIGGER comments_fts_ai; DROP TRIGGER comments_fts_ad; PRAGMA user_version = 4`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	db, tn = open(t, path)
	defer db.Close()
	defer tn.Close()
	if hits, err := db.Search(context.Background(), "walrus"); err != nil || !hits.Contains(n) || hits.GetCardinality() != 1 {
		t.Fatalf("backfilled search: %v %v", hits.ToArray(), err)
	}
	ftsIntact(t, db)
}

// A search returns every match up to SearchCap; over it, it is refused with
// too_broad rather than handing back an arbitrary subset.
func TestSearchCap(t *testing.T) {
	db, _ := open(t, filepath.Join(t.TempDir(), "w.db"))
	defer db.Close()
	insert := func(from, to int) {
		t.Helper()
		tx, err := db.w.Begin()
		if err != nil {
			t.Fatal(err)
		}
		for i := from; i < to; i++ {
			body := "common"
			if i%2 == 0 {
				body += " even"
			}
			if _, err := tx.Exec(`INSERT INTO tickets_fts(rowid, title, body) VALUES (?, 'row', ?)`, i, body); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	insert(1, SearchCap+1)
	for _, q := range []string{"common", "comm*"} {
		hits, err := db.Search(ctx, q)
		if err != nil || hits.GetCardinality() != SearchCap {
			t.Fatalf("%q at the cap: %v hits, %v", q, hits.GetCardinality(), err)
		}
	}
	insert(SearchCap+1, SearchCap+2)
	for _, q := range []string{"common", "comm*"} {
		_, err := db.Search(ctx, q)
		var me *model.Error
		if !errors.As(err, &me) || me.Code != model.CodeTooBroad || me.Hint == "" {
			t.Fatalf("%q over the cap: %v", q, err)
		}
	}
	if hits, err := db.Search(ctx, "common even"); err != nil || hits.GetCardinality() != (SearchCap+1)/2 {
		t.Fatalf("narrower term: %v hits, %v", hits.GetCardinality(), err)
	}
}
