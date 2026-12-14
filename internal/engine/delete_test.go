package engine

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

func ver(v uint64) *uint64 { return &v }

func del(t *testing.T, tn *Tenant, a model.Actor, id string, v *uint64) (*DeleteResult, error) {
	t.Helper()
	return do(t, tn, a, func(tx *Tx) (*DeleteResult, error) { return tx.Delete(n(id), v) })
}

func get(t *testing.T, tn *Tenant, id string) *model.Ticket {
	t.Helper()
	var tk *model.Ticket
	_ = tn.Read(func(s *State) error { tk = s.ticket(n(id)); return nil })
	return tk
}

func TestDeleteTicket(t *testing.T) {
	tn, p, _ := newTenant(t)
	a := create(t, tn, CreateInput{Title: "A"})
	b := create(t, tn, CreateInput{Title: "B"})

	// Write scope is refused, pointing at cancel.
	_, err := del(t, tn, alice, a, ver(1))
	if code(err) != model.CodeForbidden || err.(*model.Error).Hint != CancelInsteadHint {
		t.Fatalf("write scope: %v", err)
	}
	// if_version is mandatory, and checked.
	if _, err := del(t, tn, admin, a, nil); code(err) != model.CodeInvalid {
		t.Fatalf("missing if_version: %v", err)
	}
	if _, err := del(t, tn, admin, a, ver(7)); code(err) != model.CodeConflict {
		t.Fatalf("stale if_version: %v", err)
	}

	before := len(p.batches)
	r := must(del(t, tn, admin, b, ver(1)))
	if r.ID != b || !r.Deleted {
		t.Fatalf("result %+v", r)
	}
	if get(t, tn, b) != nil {
		t.Fatal("ticket still in state")
	}
	batch := p.batches[len(p.batches)-1]
	if len(p.batches) != before+1 || !slices.Contains(batch.Deleted, n(b)) {
		t.Fatalf("batch did not delete the row: %+v", batch)
	}
	ev := batch.Events[len(batch.Events)-1]
	if ev.Type != model.EvTicketDeleted || ev.ID != b || string(ev.Payload) != `{"version":1}` {
		t.Fatalf("event %+v %s", ev, ev.Payload)
	}
	if _, err := del(t, tn, admin, b, ver(1)); code(err) != model.CodeNotFound {
		t.Fatalf("second delete: %v", err)
	}

	// B was the newest ticket: its id is never handed out again.
	c := create(t, tn, CreateInput{Title: "C"})
	if c != "T-3" {
		t.Fatalf("id reused: next create got %s", c)
	}
	_ = a
}

func TestDeleteRefusals(t *testing.T) {
	tn, _, _ := newTenant(t)
	parent := create(t, tn, CreateInput{Title: "parent"})
	kid := create(t, tn, CreateInput{Title: "kid", Parent: parent})
	dep := create(t, tn, CreateInput{Title: "dep"})
	user := create(t, tn, CreateInput{Title: "user", DependsOn: []string{dep}})

	_, err := del(t, tn, admin, parent, ver(1))
	if code(err) != model.CodeInUse || !slices.Equal(err.(*model.Error).Extra["children"].([]string), []string{kid}) {
		t.Fatalf("children: %v", err)
	}
	// A closed child still blocks: its parent link would dangle.
	must(do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Complete(n(kid), nil) }))
	if _, err := del(t, tn, admin, parent, ver(1)); code(err) != model.CodeInUse {
		t.Fatalf("closed child: %v", err)
	}

	_, err = del(t, tn, admin, dep, ver(1))
	if code(err) != model.CodeInUse || !slices.Equal(err.(*model.Error).Extra["dependents"].([]string), []string{user}) {
		t.Fatalf("open dependent: %v", err)
	}

	// Leased by someone else: refused even for an admin, naming the holder.
	claimIDs(t, tn, alice, dep)
	_, err = del(t, tn, admin, dep, ver(1))
	if code(err) != model.CodeLeaseHeld || err.(*model.Error).Extra["holder"] != "alice" {
		t.Fatalf("foreign lease: %v", err)
	}
}

func TestDeleteStripsEdgesAndReleasesOwnLease(t *testing.T) {
	tn, p, _ := newTenant(t)
	x := create(t, tn, CreateInput{Title: "x"})
	done := create(t, tn, CreateInput{Title: "done dependent", DependsOn: []string{x}})
	linker := create(t, tn, CreateInput{Title: "open linker", Links: []LinkView{{Type: "relates", Target: x}}})
	must(do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Complete(n(done), nil) }))
	claimIDs(t, tn, admin, x)

	must(del(t, tn, admin, x, ver(1)))
	if d := get(t, tn, done); len(d.DependsOn) != 0 || d.Version != 3 {
		t.Fatalf("done dependent not stripped: %+v", d)
	}
	if l := get(t, tn, linker); len(l.Links) != 0 || l.Version != 2 {
		t.Fatalf("link not stripped: %+v", l)
	}
	var types []string
	for _, e := range p.batches[len(p.batches)-1].Events {
		types = append(types, e.Type)
	}
	want := []string{model.EvTicketUpdated, model.EvTicketUpdated, model.EvLeaseReleased, model.EvTicketDeleted}
	if !slices.Equal(types, want) {
		t.Fatalf("events %v, want %v", types, want)
	}
	_ = tn.Read(func(s *State) error {
		if s.leases[n(x)] != nil || s.leased.Contains(n(x)) {
			t.Fatal("lease left behind")
		}
		return nil
	})
}

func TestDeleteUnblocksContainer(t *testing.T) {
	tn, _, _ := newTenant(t)
	parent := create(t, tn, CreateInput{Title: "parent"})
	kid := create(t, tn, CreateInput{Title: "kid", Parent: parent})
	if r := claimIDs(t, tn, alice, parent); r.Why[parent] != "has open children" {
		t.Fatalf("container claimable: %+v", r)
	}
	must(del(t, tn, admin, kid, ver(1)))
	if r := claimIDs(t, tn, alice, parent); len(r.Tickets) != 1 || r.Tickets[0].ID != parent {
		t.Fatalf("parent not claimable after its only child was deleted: %+v", r)
	}
}

func TestDeleteRollsBackInBatch(t *testing.T) {
	tn, _, _ := newTenant(t)
	x := create(t, tn, CreateInput{Title: "x"})
	create(t, tn, CreateInput{Title: "linker", Links: []LinkView{{Type: "relates", Target: x}}})
	before := snapshotJSON(t, tn)
	_, err := tn.Do(t.Context(), admin, "", func(tx *Tx) (any, error) {
		if _, err := tx.Delete(n(x), ver(1)); err != nil {
			return nil, err
		}
		return nil, model.Invalid("later op failed")
	})
	if code(err) != model.CodeInvalid {
		t.Fatalf("err %v", err)
	}
	if after := snapshotJSON(t, tn); after != before {
		t.Fatalf("rollback left changes:\n%s\n%s", before, after)
	}
}

// A comment's outcome is passed, failed or absent (T-224); the store
// round-trip test checks it replays.
func TestCommentOutcome(t *testing.T) {
	tn, _, _ := newTenant(t)
	a := create(t, tn, CreateInput{Title: "a"})
	for _, o := range []string{"", model.OutcomePassed, model.OutcomeFailed} {
		if _, err := do(t, tn, alice, func(tx *Tx) (*CommentResult, error) { return tx.Comment(n(a), "c", o) }); err != nil {
			t.Fatalf("outcome %q: %v", o, err)
		}
	}
	if _, err := do(t, tn, alice, func(tx *Tx) (*CommentResult, error) { return tx.Comment(n(a), "c", "done") }); code(err) != model.CodeInvalid {
		t.Fatalf("outcome done: %v", err)
	}
}

// The batch comment op carries an outcome, so a stage reports its result
// and hands off in one atomic call (T-228).
func TestBatchCommentOutcome(t *testing.T) {
	tn, p, _ := newTenant(t)
	a := create(t, tn, CreateInput{Title: "a"})
	claimIDs(t, tn, alice, a)
	batch := func(raw string) (*BatchResult, error) {
		var ops []BatchOp
		must0(t, json.Unmarshal([]byte(raw), &ops))
		return do(t, tn, alice, func(tx *Tx) (*BatchResult, error) { return tx.Batch(ops) })
	}
	must(batch(`[
		{"op":"comment","id":"` + a + `","body":"stage done","outcome":"passed"},
		{"op":"advance","id":"` + a + `","to":"in_review"}
	]`))
	last := p.batches[len(p.batches)-1]
	if len(last.Comments) != 1 || last.Comments[0].Outcome != model.OutcomePassed {
		t.Fatalf("comments %+v", last.Comments)
	}
	if st := statusOf(t, tn, a); st != "in_review" {
		t.Fatalf("status %s", st)
	}

	// The outcome is validated like add_comment's, and a failed batch
	// leaves neither the comment nor its outcome.
	before, batches := snapshotJSON(t, tn), len(p.batches)
	_, err := batch(`[{"op":"comment","id":"` + a + `","body":"x","outcome":"done"}]`)
	if code(err) != model.CodeInvalid || err.(*model.Error).Extra["op_index"] != 0 {
		t.Fatalf("outcome done: %v", err)
	}
	_, err = batch(`[
		{"op":"comment","id":"` + a + `","body":"x","outcome":"failed"},
		{"op":"advance","id":"` + a + `","to":"nope"}
	]`)
	if err == nil {
		t.Fatal("advance to an unknown status must fail")
	}
	if after := snapshotJSON(t, tn); after != before || len(p.batches) != batches {
		t.Fatalf("failed batch left changes:\n%s\n%s", before, after)
	}
	var outcomes int
	must0(t, tn.Read(func(s *State) error { outcomes = len(s.outcomes); return nil }))
	if outcomes != 1 {
		t.Fatalf("outcomes %d, want 1", outcomes)
	}
}

func TestDeleteComment(t *testing.T) {
	tn, p, _ := newTenant(t)
	a := create(t, tn, CreateInput{Title: "a"})
	b := create(t, tn, CreateInput{Title: "b"})
	c := must(do(t, tn, alice, func(tx *Tx) (*CommentResult, error) { return tx.Comment(n(a), "hello", "") }))
	delC := func(actor model.Actor, id string, cid uint64) (*DeleteResult, error) {
		return do(t, tn, actor, func(tx *Tx) (*DeleteResult, error) { return tx.DeleteComment(n(id), cid) })
	}
	// Someone else's comment is forbidden to a write token; a read token is
	// refused even for its principal's own comment.
	if _, err := delC(bob, a, c.Comment); code(err) != model.CodeForbidden || err.(*model.Error).Hint != OwnCommentHint {
		t.Fatalf("other author: %v", err)
	}
	reader := model.Actor{Workspace: "w", Name: "alice", Scope: model.ScopeRead}
	if _, err := delC(reader, a, c.Comment); code(err) != model.CodeForbidden {
		t.Fatalf("read scope: %v", err)
	}
	// The author deletes their own with a write token.
	mine := must(do(t, tn, alice, func(tx *Tx) (*CommentResult, error) { return tx.Comment(n(a), "mine", "") }))
	if r, err := delC(alice, a, mine.Comment); err != nil || !r.Deleted {
		t.Fatalf("own comment: %+v %v", r, err)
	}
	if _, err := delC(alice, a, mine.Comment); code(err) != model.CodeNotFound {
		t.Fatalf("own comment twice: %v", err)
	}
	// A rolled-back delete leaves the author index intact.
	if _, err := do(t, tn, alice, func(tx *Tx) (*DeleteResult, error) {
		if _, err := tx.DeleteComment(n(a), c.Comment); err != nil {
			return nil, err
		}
		return nil, model.Invalid("abort")
	}); code(err) != model.CodeInvalid {
		t.Fatalf("aborted delete: %v", err)
	}
	if _, err := delC(bob, a, c.Comment); code(err) != model.CodeForbidden {
		t.Fatalf("after rollback: %v", err)
	}
	if _, err := delC(admin, b, c.Comment); code(err) != model.CodeNotFound {
		t.Fatalf("wrong ticket: %v", err)
	}
	if _, err := delC(admin, a, 99); code(err) != model.CodeNotFound {
		t.Fatalf("unknown comment: %v", err)
	}
	// An admin deletes anyone's.
	r := must(delC(admin, a, c.Comment))
	if r.ID != a || r.Comment != c.Comment || !r.Deleted {
		t.Fatalf("result %+v", r)
	}
	last := p.batches[len(p.batches)-1]
	if !slices.Equal(last.DeletedComments, []uint64{c.Comment}) || last.Events[0].Type != model.EvCommentDeleted {
		t.Fatalf("batch %+v", last)
	}
	if _, err := delC(admin, a, c.Comment); code(err) != model.CodeNotFound {
		t.Fatalf("second delete: %v", err)
	}
	// A comment id is never reused, and comments go with their ticket.
	c2 := must(do(t, tn, alice, func(tx *Tx) (*CommentResult, error) { return tx.Comment(n(b), "on b", "") }))
	if c2.Comment != mine.Comment+1 {
		t.Fatalf("comment id %d reused", c2.Comment)
	}
	must(del(t, tn, admin, b, ver(1)))
	if _, err := delC(admin, b, c2.Comment); code(err) != model.CodeNotFound {
		t.Fatalf("comment of a deleted ticket: %v", err)
	}
}

// TestReplayDelete checks replay reproduces live state across deletes.
func TestReplayDelete(t *testing.T) {
	tn, p, c := newTenant(t)
	x := create(t, tn, CreateInput{Title: "x"})
	done := create(t, tn, CreateInput{Title: "done", DependsOn: []string{x}})
	create(t, tn, CreateInput{Title: "linker", Links: []LinkView{{Type: "relates", Target: x}}})
	must(do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Complete(n(done), nil) }))
	must(do(t, tn, alice, func(tx *Tx) (*CommentResult, error) { return tx.Comment(n(x), "gone with x", "") }))
	keep := must(do(t, tn, alice, func(tx *Tx) (*CommentResult, error) { return tx.Comment(n(done), "keep", "") }))
	drop := must(do(t, tn, alice, func(tx *Tx) (*CommentResult, error) { return tx.Comment(n(done), "drop", "") }))
	claimIDs(t, tn, admin, x)
	c.add(time.Second)
	must(do(t, tn, admin, func(tx *Tx) (*DeleteResult, error) { return tx.DeleteComment(n(done), drop.Comment) }))
	must(del(t, tn, admin, x, ver(1)))
	last := create(t, tn, CreateInput{Title: "last"})
	must(del(t, tn, admin, last, ver(1)))

	rp := NewReplayer()
	for _, b := range p.batches {
		for _, e := range b.Events {
			if err := rp.Apply(e); err != nil {
				t.Fatal(err)
			}
		}
	}
	live := snapshotJSON(t, tn)
	replayed, _ := json.Marshal(rp.State().Snapshot())
	if string(replayed) != live {
		t.Fatalf("replay differs:\nlive     %s\nreplayed %s", live, replayed)
	}
	if len(rp.Comments) != 1 || rp.Comments[0].ID != keep.Comment {
		t.Fatalf("replayed comments %+v", rp.Comments)
	}
	// The comment index (ticket and author) replays too.
	var liveOwners []CommentOwner
	_ = tn.Read(func(s *State) error { liveOwners = s.Snapshot().CommentOwners; return nil })
	if got := rp.State().Snapshot().CommentOwners; !slices.Equal(got, liveOwners) || got[keep.Comment] != (CommentOwner{N: n(done), Author: alice.Name}) {
		t.Fatalf("comment owners: live %+v, replayed %+v", liveOwners, got)
	}
	if rp.State().nextN() != n(last)+1 {
		t.Fatalf("replayed next id %d, want %d", rp.State().nextN(), n(last)+1)
	}
}
