package engine

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

// A desk's score is the passed outcome comments its identity posted, all
// time (T-203): credited to (author, the token's agent), which comment.added
// carries. GET /v1/agents/passed sends each identity's as [ticket n, comment
// id] pairs, and the client counts those on the tickets in view. Status changes score
// nothing: an advance, a hold-advance, a complete or a human's move. A failed
// outcome, a deleted comment, a deleted ticket's and a rolled-back one don't
// count. Replay and a reload reproduce it.
func TestDeskScore(t *testing.T) {
	tn, p, c := newTenant(t)
	impl := alice
	impl.Agent = "impl"
	rev := bob
	rev.Agent = "rev"
	comment := func(a model.Actor, id, outcome string) uint64 {
		t.Helper()
		return must(do(t, tn, a, func(tx *Tx) (*CommentResult, error) { return tx.Comment(n(id), "stage report", outcome) })).Comment
	}
	type pairs = map[AgentKey][][2]uint64
	passed := func(s *State) pairs {
		out := pairs{}
		r := s.Passed()
		if r.Seq != s.seq {
			t.Fatalf("passed at seq %d, state at %d", r.Seq, s.seq)
		}
		for _, a := range r.Agents {
			out[AgentKey{a.Principal, a.Agent}] = a.Passed
		}
		return out
	}
	read := func() (got pairs) {
		must0(t, tn.Read(func(s *State) error { got = passed(s); return nil }))
		return got
	}
	want := func(got, w pairs) {
		t.Helper()
		// Not mustJSON: encoding/json can't marshal a struct-keyed map.
		if !maps.EqualFunc(got, w, slices.Equal) {
			t.Fatalf("passed = %v, want %v", got, w)
		}
	}
	pair := func(id string, c uint64) [2]uint64 { return [2]uint64{uint64(n(id)), c} }

	// Last week's outcome counts: the score has no window.
	old := create(t, tn, CreateInput{Title: "last week"})
	claimIDs(t, tn, impl, old)
	o1 := comment(impl, old, model.OutcomePassed)
	c.add(7 * 24 * time.Hour)

	// The implementer moves its ticket on (hold, then plain advance): no score.
	a := create(t, tn, CreateInput{Title: "a"})
	claimIDs(t, tn, impl, a)
	must(advanceHold(t, tn, impl, a, "in_progress"))
	must(do(t, tn, impl, func(tx *Tx) (*WriteResult, error) { return tx.Advance(n(a), "in_review", nil, false) }))
	want(read(), pairs{{"alice", "impl"}: {pair(old, o1)}})
	// Its passed outcome scores, and comment.added carries the agent.
	o2 := comment(impl, a, model.OutcomePassed)
	evs := p.batches[len(p.batches)-1].Events
	var pl map[string]any
	_ = json.Unmarshal(evs[len(evs)-1].Payload, &pl)
	if pl["agent"] != "impl" || pl["outcome"] != "passed" {
		t.Fatalf("comment.added payload %s", evs[len(evs)-1].Payload)
	}

	// The reviewer: an ordinary comment and a failed outcome score nothing;
	// its passed outcome does, and completing adds nothing.
	claimIDs(t, tn, rev, a)
	comment(rev, a, "")
	comment(rev, a, model.OutcomeFailed)
	o3 := comment(rev, a, model.OutcomePassed)
	must(do(t, tn, rev, func(tx *Tx) (*WriteResult, error) { return tx.Complete(n(a), nil) }))

	// The principal as its own agent is another identity; a human's move
	// (no lease) scores nothing, and neither does an admin's comment.
	b := create(t, tn, CreateInput{Title: "b"})
	claimIDs(t, tn, alice, b)
	o4 := comment(alice, b, model.OutcomePassed)
	o5 := comment(alice, b, model.OutcomePassed)
	st := "done"
	must(do(t, tn, admin, func(tx *Tx) (*WriteResult, error) { return tx.Update(n(b), &UpdateInput{Status: &st}) }))
	comment(admin, b, "")

	// A deleted outcome comment, and one on a deleted ticket, no longer count.
	gone := comment(impl, a, model.OutcomePassed)
	must(do(t, tn, impl, func(tx *Tx) (*DeleteResult, error) { return tx.DeleteComment(n(a), gone) }))
	d := create(t, tn, CreateInput{Title: "deleted"})
	comment(impl, d, model.OutcomePassed)
	must(do(t, tn, admin, func(tx *Tx) (*DeleteResult, error) {
		v := tx.s.ticket(n(d)).Version
		return tx.Delete(n(d), &v)
	}))

	// A rolled-back outcome leaves nothing behind.
	undone := errors.New("undone")
	if _, err := tn.Do(t.Context(), impl, "", func(tx *Tx) (any, error) {
		if _, err := tx.Comment(n(a), "rolled back", model.OutcomePassed); err != nil {
			return nil, err
		}
		return nil, undone
	}); err != undone {
		t.Fatalf("comment = %v, want the forced rollback", err)
	}

	w := pairs{
		{"alice", "impl"}: {pair(old, o1), pair(a, o2)},
		{"bob", "rev"}:    {pair(a, o3)},
		{"alice", ""}:     {pair(b, o4), pair(b, o5)},
	}
	want(read(), w)

	// Replay reproduces the projection, agent included, and so does a
	// reload from it.
	live := snapshotJSON(t, tn)
	rs := replayAll(t, p)
	if bj, _ := json.Marshal(rs.Snapshot()); string(bj) != live {
		t.Fatalf("replay mismatch:\n%s\n%s", live, bj)
	}
	want(passed(rs), w)
	want(passed(NewState(rs.Snapshot())), w)
	// The failed one is kept (the sprint report reads it), the deleted ones are not.
	var failed int
	for _, o := range rs.Snapshot().Outcomes {
		if !o.Passed {
			failed++
			if o.Agent != "rev" {
				t.Fatalf("failed outcome by agent %q", o.Agent)
			}
		}
	}
	if failed != 1 || len(rs.Snapshot().Outcomes) != 6 {
		t.Fatalf("outcomes = %+v", rs.Snapshot().Outcomes)
	}
}
