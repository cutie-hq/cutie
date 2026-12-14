package engine

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

// A desk's score is the passed outcome comments its identity posted since
// the day's start (T-203): credited to (author, the token's agent), which
// comment.added carries. Status changes score nothing: an advance, a
// hold-advance, a complete or a human's move. A failed outcome, one before
// the window, a deleted comment, a deleted ticket's and a rolled-back one
// don't count. Replay and a reload reproduce it.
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
	scores := func(s *State, since time.Time) map[AgentKey]int {
		out := map[AgentKey]int{}
		for _, a := range s.Board(since).Agents {
			if a.PassedToday != 0 {
				out[AgentKey{a.Principal, a.Agent}] = a.PassedToday
			}
		}
		return out
	}
	read := func(since time.Time) (got map[AgentKey]int) {
		must0(t, tn.Read(func(s *State) error { got = scores(s, since); return nil }))
		return got
	}
	want := func(got map[AgentKey]int, w map[AgentKey]int) {
		t.Helper()
		if mustJSON(got) != mustJSON(w) {
			t.Fatalf("scores = %v, want %v", got, w)
		}
	}

	// Yesterday's outcome, before the window.
	old := create(t, tn, CreateInput{Title: "yesterday"})
	claimIDs(t, tn, impl, old)
	comment(impl, old, model.OutcomePassed)
	c.add(24 * time.Hour)
	day := c.now().Truncate(24 * time.Hour)

	// The implementer moves its ticket on (hold, then plain advance): no score.
	a := create(t, tn, CreateInput{Title: "a"})
	claimIDs(t, tn, impl, a)
	must(advanceHold(t, tn, impl, a, "in_progress"))
	must(do(t, tn, impl, func(tx *Tx) (*WriteResult, error) { return tx.Advance(n(a), "in_review", nil, false) }))
	want(read(day), map[AgentKey]int{})
	// Its passed outcome scores, and comment.added carries the agent.
	comment(impl, a, model.OutcomePassed)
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
	comment(rev, a, model.OutcomePassed)
	must(do(t, tn, rev, func(tx *Tx) (*WriteResult, error) { return tx.Complete(n(a), nil) }))

	// The principal as its own agent is another identity; a human's move
	// (no lease) scores nothing, and neither does an admin's comment.
	b := create(t, tn, CreateInput{Title: "b"})
	claimIDs(t, tn, alice, b)
	comment(alice, b, model.OutcomePassed)
	comment(alice, b, model.OutcomePassed)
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

	w := map[AgentKey]int{{"alice", "impl"}: 1, {"bob", "rev"}: 1, {"alice", ""}: 2}
	want(read(day), w)
	// From the beginning, yesterday's counts too.
	want(read(time.Time{}), map[AgentKey]int{{"alice", "impl"}: 2, {"bob", "rev"}: 1, {"alice", ""}: 2})
	// After the last outcome: nothing.
	want(read(c.now().Add(time.Second)), map[AgentKey]int{})

	// Replay reproduces the projection, agent included, and so does a
	// reload from it.
	live := snapshotJSON(t, tn)
	rs := replayAll(t, p)
	if bj, _ := json.Marshal(rs.Snapshot()); string(bj) != live {
		t.Fatalf("replay mismatch:\n%s\n%s", live, bj)
	}
	want(scores(rs, day), w)
	want(scores(NewState(rs.Snapshot()), day), w)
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
