package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/model"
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
		{"op":"create","ref":"$b","parent":"$e","title":"Session API","depends_on":["$a"],"links":[{"type":"relates","id":"$e"},{"type":"mr","url":"https://git.example.com/g/r/-/merge_requests/1"}]},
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
	do(t, tn, "", func(tx *engine.Tx) (any, error) {
		return tx.Update(2, &engine.UpdateInput{AddLinks: []engine.LinkView{{Type: "mr", URL: "https://git.example.com/g/r/-/merge_requests/2"}}})
	})
	// Held by one of alice's agents: the agent must round-trip and replay (T-190).
	fizz := alice
	fizz.Agent = "fizz"
	last, err := tn.Do(context.Background(), fizz, "", func(tx *engine.Tx) (any, error) { return tx.Claim(&engine.ClaimInput{}) })
	if err != nil {
		t.Fatal(err)
	}
	held := num(last.Value.(*engine.ClaimResult).Ticket.ID)
	// A renewed lease that is still held: renewed_at must round-trip and replay.
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Heartbeat(held) })
	// A hook: its config is a projection; its URL, secret and cursor are
	// side tables that must survive the reload too (T-101).
	hookAt := time.Date(2026, 3, 4, 5, 6, 7, 8, time.UTC)
	do(t, tn, "", func(tx *engine.Tx) (any, error) {
		return tx.CreateHook("h_1", "https://example.com/in", "sec", engine.HookFilter{Types: []string{"ticket"}}, 1, hookAt)
	})
	do(t, tn, "", func(tx *engine.Tx) (any, error) {
		return nil, tx.SetHookStatus("h_1", engine.HookStatus{Cursor: 5, CursorTS: hookAt, FailingSince: hookAt, LastError: "HTTP 503"})
	})
	// An import's historical reporter, comment author and times, none of
	// them members, round-trip and replay (T-238).
	var imp []engine.BatchOp
	if err := json.Unmarshal([]byte(`[
		{"op":"create","ref":"$i","title":"Imported","reporter":"Anna K.","created_at":"2025-03-01T09:30:00Z"},
		{"op":"comment","id":"$i","body":"from the old tracker","author":"ex-colleague","created_at":"2025-03-02T10:00:00Z"}
	]`), &imp); err != nil {
		t.Fatal(err)
	}
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Batch(imp) })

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
	// fizz's first lease gave it an avatar: it round-trips and replays (T-191).
	if !strings.Contains(before, `"reporter":"Anna K."`) || !strings.Contains(before, `"created_at":"2025-03-01T09:30:00Z"`) {
		t.Fatalf("no imported reporter and time in %s", before)
	}
	if !strings.Contains(before, `{"principal":"alice","agent":"fizz","avatar":`) {
		t.Fatalf("no avatar for alice (fizz) in %s", before)
	}
	_ = tn.Read(func(s *engine.State) error {
		_, sec, st, ok := s.Hook("h_1")
		want := engine.HookStatus{Cursor: 5, CursorTS: hookAt, FailingSince: hookAt, LastError: "HTTP 503"}
		if !ok || sec != (engine.HookSecret{URL: "https://example.com/in", Secret: "sec"}) || st != want {
			t.Errorf("hook side state after reload: %+v %+v", sec, st)
		}
		return nil
	})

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
	if string(cj) != string(rj) || len(comments) != 2 || comments[1].Author != "ex-colleague" || comments[1].CreatedAt.Year() != 2025 {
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
	// One MATCH, so the words up to SearchMaxWords search fine (an
	// INTERSECT per word stopped at SQLite's 500 compound terms); past it
	// the search is invalid (T-211, TestSearchTextCap).
	if hits, err := db.Search(context.Background(), strings.Repeat("session ", SearchMaxWords)); err != nil || !hits.Contains(3) {
		t.Fatalf("%d-word search: %v", SearchMaxWords, err)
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

// TestLabelCreationOrder pins the snapshot's label order to creation order,
// not name order, live, after a reload and after a replay: the UI colours a
// key's values by their position within it (T-192), so a value must never
// move.
func TestLabelCreationOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.db")
	db, tn := open(t, path)
	project(t, tn, "T", "Main")
	do(t, tn, "", func(tx *engine.Tx) (any, error) {
		return tx.Create(&engine.CreateInput{Title: "a", Labels: []string{"area:z", "area:a"}})
	})
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.CreateLabels([]string{"area:m"}) })
	do(t, tn, "", func(tx *engine.Tx) (any, error) {
		return tx.Create(&engine.CreateInput{Title: "b", Labels: []string{"area:a", "area:b"}})
	})
	want := []string{"area:z", "area:a", "area:m", "area:b"}
	check := func(when string, s *engine.State) {
		t.Helper()
		if got := s.Board().Labels; !slices.Equal(got, want) {
			t.Errorf("%s: labels %v, want %v", when, got, want)
		}
	}
	_ = tn.Read(func(s *engine.State) error { check("live", s); return nil })
	tn.Close()
	db.Close()

	db, tn = open(t, path)
	defer db.Close()
	defer tn.Close()
	_ = tn.Read(func(s *engine.State) error { check("reload", s); return nil })

	rp := engine.NewReplayer()
	if err := db.AllEvents(context.Background(), rp.Apply); err != nil {
		t.Fatal(err)
	}
	check("replay", rp.State())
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
		r := do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Comment(n, body, "") })
		return r.Value.(*engine.CommentResult).Comment
	}
	y := create(engine.CreateInput{Title: "keeper"})
	x := create(engine.CreateInput{Title: "zebra crossing", Body: "stripes", Links: []engine.LinkView{{Type: "relates", Target: model.FormatID("T", y)}}})
	do(t, tn, "", func(tx *engine.Tx) (any, error) {
		return tx.Update(y, &engine.UpdateInput{Links: &[]engine.LinkView{{Type: "relates", Target: model.FormatID("T", x)}}})
	})
	comment(x, "goes with x")
	// Outcomes posted as an agent (T-203): the projection keeps the agent
	// and the live outcomes, which reload and replay reproduce.
	asAgent := func(body string) uint64 {
		a := alice
		a.Agent = "impl"
		r, err := tn.Do(context.Background(), a, "", func(tx *engine.Tx) (any, error) { return tx.Comment(y, body, model.OutcomePassed) })
		if err != nil {
			t.Fatal(err)
		}
		return r.Value.(*engine.CommentResult).Comment
	}
	keep := asAgent("stays")
	drop := asAgent("dropped")
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.DeleteComment(y, drop) })
	// Added and deleted in one command (so one group commit): no row left.
	do(t, tn, "", func(tx *engine.Tx) (any, error) {
		c, err := tx.Comment(y, "fleeting", "")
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
	if string(cj) != string(rj) || len(comments) != 1 || comments[0].ID != keep || comments[0].Outcome != model.OutcomePassed ||
		comments[0].Agent != "impl" || rp.Comments[0].Agent != "impl" {
		t.Fatalf("comments: stored %s, replayed %s", cj, rj)
	}
	if os := rp.State().Snapshot().Outcomes; len(os) != 1 || os[0].ID != keep || os[0].Agent != "impl" || !os[0].Passed {
		t.Fatalf("outcomes = %+v", os)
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

// ftsIntact runs FTS5's integrity check on both full-text tables, then
// checks each holds exactly what the tables derive: a scratch index built
// from ticket_text must have the same token instances in tickets_fts
// (term, ticket, column, offset), and one built from the tickets' title and
// body and the comments the same words in search_words (term, row).
func ftsIntact(t *testing.T, db *DB) {
	t.Helper()
	for _, tbl := range []string{"tickets_fts", "search_words"} {
		if _, err := db.w.Exec(`INSERT INTO ` + tbl + `(` + tbl + `, rank) VALUES ('integrity-check', 1)`); err != nil {
			t.Fatalf("%s integrity-check: %v", tbl, err)
		}
	}
	if _, err := db.w.Exec(`
		CREATE VIRTUAL TABLE fts_want USING fts5(title, body, comments, content='', contentless_delete=1, tokenize='porter unicode61');
		INSERT INTO fts_want(rowid, title, body, comments) SELECT * FROM ticket_text;
		CREATE VIRTUAL TABLE fts_want_v USING fts5vocab(fts_want, 'instance');
		CREATE VIRTUAL TABLE fts_got_v USING fts5vocab(tickets_fts, 'instance');
		CREATE VIRTUAL TABLE words_want USING fts5(text, content='', contentless_delete=1, detail='none', tokenize='unicode61');
		INSERT INTO words_want(rowid, text) SELECT -n, title || char(10) || body FROM tickets UNION ALL SELECT id, body FROM comments;
		CREATE VIRTUAL TABLE words_want_v USING fts5vocab(words_want, 'instance');
		CREATE VIRTUAL TABLE words_got_v USING fts5vocab(search_words, 'instance')`); err != nil {
		t.Fatal(err)
	}
	defer db.w.Exec(`DROP TABLE fts_got_v; DROP TABLE fts_want_v; DROP TABLE fts_want;
		DROP TABLE words_got_v; DROP TABLE words_want_v; DROP TABLE words_want`)
	for _, v := range []struct{ got, want, what string }{
		{"fts_got_v", "fts_want_v", "tickets_fts token instances"},
		{"words_got_v", "words_want_v", "search_words (word, row) pairs"},
	} {
		var extra, missing, total int
		if err := db.w.QueryRow(`SELECT
			(SELECT count(*) FROM (SELECT * FROM `+v.got+` EXCEPT SELECT * FROM `+v.want+`)),
			(SELECT count(*) FROM (SELECT * FROM `+v.want+` EXCEPT SELECT * FROM `+v.got+`)),
			(SELECT count(*) FROM `+v.want+`)`).Scan(&extra, &missing, &total); err != nil {
			t.Fatal(err)
		}
		if extra != 0 || missing != 0 || total == 0 {
			t.Fatalf("index vs tables: %d stale, %d missing of %d %s", extra, missing, total, v.what)
		}
	}
}

// dropSearchWords takes a database back to before migration 0007 (schema
// 6): no search_words, its vocabulary view or its triggers, no 0008
// tickets_fts_v, no 0009 attachments, no 0010 members, no 0011 reporter
// no 0013 leases.agent, no 0014 agents, no 0015 comments.outcome and no
// 0016 comments.agent.
func dropSearchWords(t *testing.T, db *DB) {
	t.Helper()
	if _, err := db.w.Exec(`
		ALTER TABLE comments DROP COLUMN agent;
		ALTER TABLE comments DROP COLUMN outcome;
		ALTER TABLE tickets DROP COLUMN reporter;
		ALTER TABLE leases DROP COLUMN agent;
		DROP TABLE agents;
		DROP TABLE attachments;
		DROP TABLE members;
		DROP TABLE tickets_fts_v;
		DROP TRIGGER search_words_ai; DROP TRIGGER search_words_au; DROP TRIGGER search_words_ad;
		DROP TRIGGER search_words_comment_ai; DROP TRIGGER search_words_comment_ad;
		DROP TABLE search_words_v; DROP TABLE search_words;
		PRAGMA user_version = 6`); err != nil {
		t.Fatal(err)
	}
}

// Migration 0006 replaces 0005's two indexes (tickets_fts over title and
// body, comments_fts over comments) with one row per ticket, and indexes
// what the workspace already has.
func TestSearchRowBackfill(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.db")
	db, tn := open(t, path)
	project(t, tn, "T", "Main")
	create := func(title, body string) uint32 {
		r := do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Create(&engine.CreateInput{Title: title, Body: body}) })
		return num(r.Value.(*engine.WriteResult).ID)
	}
	n := create("session keys", "rotate nightly")
	m := create("other", "")
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Comment(n, "walrus sighting", "") })
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Comment(n, "careful with expiry", "") })
	tn.Close()
	// Back to a schema-5 database: 0001's tickets_fts and 0005's
	// comments_fts with their triggers, both filled.
	v5, err := migrations.ReadFile("migrations/0005_comments_fts.sql")
	if err != nil {
		t.Fatal(err)
	}
	dropSearchWords(t, db)
	if _, err := db.w.Exec(`
		DROP TRIGGER tickets_fts_ai; DROP TRIGGER tickets_fts_au; DROP TRIGGER tickets_fts_ad;
		DROP TRIGGER tickets_fts_comment_ai; DROP TRIGGER tickets_fts_comment_ad;
		DROP TABLE tickets_fts; DROP VIEW ticket_text;
		CREATE VIRTUAL TABLE tickets_fts USING fts5(
		    title, body, content='tickets', content_rowid='n', tokenize='porter unicode61'
		);
		CREATE TRIGGER tickets_fts_ai AFTER INSERT ON tickets BEGIN
		    INSERT INTO tickets_fts(rowid, title, body) VALUES (new.n, new.title, new.body);
		END;
		CREATE TRIGGER tickets_fts_ad AFTER DELETE ON tickets BEGIN
		    INSERT INTO tickets_fts(tickets_fts, rowid, title, body) VALUES ('delete', old.n, old.title, old.body);
		END;
		CREATE TRIGGER tickets_fts_au AFTER UPDATE ON tickets
		WHEN old.title IS NOT new.title OR old.body IS NOT new.body BEGIN
		    INSERT INTO tickets_fts(tickets_fts, rowid, title, body) VALUES ('delete', old.n, old.title, old.body);
		    INSERT INTO tickets_fts(rowid, title, body) VALUES (new.n, new.title, new.body);
		END;
		INSERT INTO tickets_fts(tickets_fts) VALUES ('rebuild');` + string(v5) + `
		PRAGMA user_version = 5`); err != nil {
		t.Fatal(err)
	}
	var c int
	if err := db.w.QueryRow(`SELECT count(*) FROM comments_fts WHERE comments_fts MATCH 'walrus'`).Scan(&c); err != nil || c != 1 {
		t.Fatalf("schema-5 setup: %d %v", c, err)
	}
	db.Close()

	db, tn = open(t, path)
	defer db.Close()
	defer tn.Close()
	for q, want := range map[string]uint32{"walrus": n, "session expiry": n, "sess* walr* nightly": n, "other": m} {
		if hits, err := db.Search(context.Background(), q); err != nil || !hits.Contains(want) || hits.GetCardinality() != 1 {
			t.Fatalf("backfilled search %q: %v %v", q, hits.ToArray(), err)
		}
	}
	var left int
	if err := db.w.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name LIKE 'comments_fts%'`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("comments_fts objects left: %d %v", left, err)
	}
	ftsIntact(t, db)
	// A rename rebuilds the row with the comments still in it.
	title := "renamed"
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Update(n, &engine.UpdateInput{Title: &title}) })
	for q, want := range map[string]uint64{"renamed walrus": 1, "session": 0} {
		if hits, err := db.Search(context.Background(), q); err != nil || hits.GetCardinality() != want {
			t.Fatalf("after rename, %q: %v %v", q, hits.ToArray(), err)
		}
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

// EachComment pages through comments in (n, id) order up to a seq, and
// holds no read snapshot while fn runs: a stalled export must not make the
// idle TRUNCATE checkpoint, and the writer it locks out, wait (T-183).
func TestEachCommentPages(t *testing.T) {
	db, _ := open(t, filepath.Join(t.TempDir(), "w.db"))
	defer db.Close()
	const total = 2*commentPage + 1
	tx, err := db.w.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for id := 1; id <= total; id++ { // seq = id; n out of id order
		if _, err := tx.Exec(`INSERT INTO comments(id, n, author, body, seq, created_at) VALUES (?, ?, 'a', 'b', ?, 0)`, id, id*7%13+1, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var got []model.Comment
	err = db.EachComment(context.Background(), total-1, func(c model.Comment) error {
		if got == nil {
			if _, err := db.w.Exec(`INSERT INTO comments(id, n, author, body, seq, created_at) VALUES (?, 1, 'a', 'later', ?, 0)`, total+1, total+1); err != nil {
				return err
			}
			var busy, logFrames, done int
			if err := db.ck.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &done); err != nil || busy != 0 {
				t.Fatalf("checkpoint while fn runs: busy %d, %v", busy, err)
			}
		}
		got = append(got, c)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != total-1 { // seq total and total+1 are past maxSeq
		t.Fatalf("got %d comments, want %d", len(got), total-1)
	}
	for i := 1; i < len(got); i++ {
		if a, b := got[i-1], got[i]; a.N > b.N || a.N == b.N && a.ID >= b.ID {
			t.Fatalf("out of order at %d: (%d,%d) then (%d,%d)", i, a.N, a.ID, b.N, b.ID)
		}
	}
}

// A database a newer qt migrated is refused with an upgrade hint, not
// opened on a schema this binary doesn't know.
func TestOpenRefusesNewerSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	latest, _ := latestMigration()
	if _, err := db.w.Exec(`PRAGMA user_version = ` + strconv.Itoa(latest+1)); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := Open(path); err == nil || !strings.Contains(err.Error(), "upgrade qt") {
		t.Fatalf("want an upgrade error, got %v", err)
	}
}

// Attachments round-trip through the projection, replay from the log, go
// with a deleted ticket, and keep their ids after a reload.
func TestAttachmentRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.db")
	db, tn := open(t, path)
	project(t, tn, "T", "Main")
	const sum = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
	create := func(title string) uint32 {
		r := do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Create(&engine.CreateInput{Title: title}) })
		return num(r.Value.(*engine.WriteResult).ID)
	}
	att := func(tx *engine.Tx, n uint32, name string) (*engine.AttachResult, error) {
		return tx.Attach(n, engine.AttachInput{Name: name, ContentType: "image/png", Size: 7, SHA256: sum, Object: "o-" + name})
	}
	x, y := create("x"), create("y")
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return att(tx, x, "gone.png") })
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return att(tx, y, "kept.png") })
	// Added and removed in one group commit: no row left.
	last := do(t, tn, "", func(tx *engine.Tx) (any, error) {
		a, err := att(tx, y, "fleeting.png")
		if err != nil {
			return nil, err
		}
		return tx.Detach(y, a.Attachment)
	}).Value.(*engine.DeleteResult).Attachment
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
	var kept []model.Attachment
	_ = tn.Read(func(s *engine.State) error { after, kept = snapJSON(t, s), s.Attachments(y); return nil })
	if before != after {
		t.Fatalf("reload mismatch:\n%s\n%s", before, after)
	}
	if len(kept) != 1 || kept[0].Name != "kept.png" || kept[0].Object != "o-kept.png" || kept[0].Author != alice.Name || kept[0].CreatedAt.IsZero() {
		t.Fatalf("kept %+v", kept)
	}
	var rows int
	if err := db.w.QueryRow(`SELECT count(*) FROM attachments`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("attachment rows = %d, %v", rows, err)
	}
	rp := engine.NewReplayer()
	if err := db.AllEvents(context.Background(), rp.Apply); err != nil {
		t.Fatal(err)
	}
	if got := snapJSON(t, rp.State()); got != before {
		t.Fatalf("replay mismatch:\n%s\n%s", before, got)
	}
	// The removed attachment was the newest; its id is not reused.
	r := do(t, tn, "", func(tx *engine.Tx) (any, error) { return att(tx, y, "next.png") })
	if id := r.Value.(*engine.AttachResult).Attachment; id != last+1 {
		t.Fatalf("attachment id after reload = %d, want %d", id, last+1)
	}
}

// The stored object is not on the wire, but the snapshot comparison (the
// one qt admin verify makes) still sees a projection whose object differs
// from the event log.
func TestAttachmentObjectCompared(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.db")
	db, tn := open(t, path)
	project(t, tn, "T", "Main")
	r := do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Create(&engine.CreateInput{Title: "x"}) })
	n := num(r.Value.(*engine.WriteResult).ID)
	do(t, tn, "", func(tx *engine.Tx) (any, error) {
		return tx.Attach(n, engine.AttachInput{Name: "a.png", ContentType: "image/png", Size: 1, SHA256: strings.Repeat("0", 64), Object: "o-a"})
	})
	tn.Close()
	if _, err := db.w.Exec(`UPDATE attachments SET object = 'o-tampered'`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	db, tn = open(t, path)
	defer db.Close()
	defer tn.Close()
	var loaded string
	_ = tn.Read(func(s *engine.State) error { loaded = snapJSON(t, s); return nil })
	rp := engine.NewReplayer()
	if err := db.AllEvents(context.Background(), rp.Apply); err != nil {
		t.Fatal(err)
	}
	replayed := snapJSON(t, rp.State())
	if loaded == replayed || !strings.Contains(loaded, `"object":"o-tampered"`) || !strings.Contains(replayed, `"object":"o-a"`) {
		t.Fatalf("tampered object not seen:\nloaded   %s\nreplayed %s", loaded, replayed)
	}
}
