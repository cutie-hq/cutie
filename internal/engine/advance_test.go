package engine

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

func advance(t *testing.T, tn *Tenant, a model.Actor, id, to string) (*WriteResult, error) {
	t.Helper()
	return do(t, tn, a, func(tx *Tx) (*WriteResult, error) { return tx.Advance(n(id), to, nil, false) })
}

func statusOf(t *testing.T, tn *Tenant, id string) string {
	t.Helper()
	var st string
	must0(t, tn.Read(func(s *State) error {
		v, err := s.Get(n(id), DefaultFields)
		st = v.Status
		return err
	}))
	return st
}

// Claiming never moves a ticket; advance hands off, to the next status or a
// named one, and releases the lease either way.
func TestAdvanceTo(t *testing.T) {
	tn, _, _ := newTenant(t)
	a := create(t, tn, CreateInput{Title: "A"})
	b := create(t, tn, CreateInput{Title: "B", DependsOn: []string{a}})

	got := claim(t, tn, alice, ClaimInput{TTL: time.Minute})
	if got.ID != a || got.Status != "todo" || got.Version != 1 {
		t.Fatalf("claim must not move or bump the ticket: %+v", got)
	}

	// Skip in_progress: hand straight to review; the lease goes.
	res := must(advance(t, tn, alice, a, "in_review"))
	if statusOf(t, tn, a) != "in_review" || res.Version != 2 {
		t.Fatalf("advance to in_review: %s %+v", statusOf(t, tn, a), res)
	}
	must0(t, tn.Read(func(s *State) error {
		if s.leases[n(a)] != nil {
			t.Fatal("advance should release the lease")
		}
		return nil
	}))

	// Same status: no-op, no version bump.
	if res := must(advance(t, tn, alice, a, "in_review")); res.Version != 2 {
		t.Fatalf("advance to current status bumped version: %+v", res)
	}
	// Backwards is allowed (changes requested).
	must(advance(t, tn, alice, a, "todo"))
	if st := statusOf(t, tn, a); st != "todo" {
		t.Fatalf("backwards advance: %s", st)
	}
	// Without to: unchanged, next status in order.
	must(advance(t, tn, alice, a, ""))
	if st := statusOf(t, tn, a); st != "in_progress" {
		t.Fatalf("plain advance: %s", st)
	}
	// Unknown status is rejected.
	if _, err := advance(t, tn, alice, a, "shipping"); code(err) != model.CodeInvalid {
		t.Fatalf("unknown status: %v", err)
	}
	// Advancing into done reports what it unblocked.
	res = must(advance(t, tn, alice, a, "done"))
	if !slices.Equal(res.Unblocked, []string{b}) {
		t.Fatalf("unblocked = %v", res.Unblocked)
	}
}

func TestBatchAdvanceTo(t *testing.T) {
	tn, _, _ := newTenant(t)
	var ops []BatchOp
	must0(t, json.Unmarshal([]byte(`[
		{"op":"create","ref":"$a","title":"A"},
		{"op":"advance","id":"$a","to":"in_review"},
		{"op":"create","ref":"$b","title":"B"},
		{"op":"advance","id":"$b"}
	]`), &ops))
	res := must(do(t, tn, alice, func(tx *Tx) (*BatchResult, error) { return tx.Batch(ops) }))
	if a, b := statusOf(t, tn, res.Refs["$a"]), statusOf(t, tn, res.Refs["$b"]); a != "in_review" || b != "in_progress" {
		t.Fatalf("batch advance: a=%s b=%s", a, b)
	}
	if err := json.Unmarshal([]byte(`[{"op":"complete","id":"T-1","to":"done"}]`), &ops); err == nil {
		t.Fatal("complete must reject an unknown to field")
	}
}

func advanceHold(t *testing.T, tn *Tenant, a model.Actor, id, to string) (*WriteResult, error) {
	t.Helper()
	return do(t, tn, a, func(tx *Tx) (*WriteResult, error) { return tx.Advance(n(id), to, nil, true) })
}

// advance with hold moves the ticket and keeps the caller's lease, with its
// own length, in the same commit: released by the status change, acquired
// again in the new status (T-77).
func TestAdvanceHold(t *testing.T) {
	tn, p, c := newTenant(t)
	a := create(t, tn, CreateInput{Title: "A"})
	claimIDs(t, tn, alice, a) // default TTL
	c.t = c.t.Add(time.Minute)

	res := must(advanceHold(t, tn, alice, a, "in_progress"))
	if statusOf(t, tn, a) != "in_progress" || res.Version != 2 {
		t.Fatalf("hold advance: %s %+v", statusOf(t, tn, a), res)
	}
	want := &LeaseView{Holder: "alice", Status: "in_progress", ExpiresAt: c.t.Add(DefaultLeaseTTL)}
	if l := res.Lease; l == nil || *l != *want {
		t.Fatalf("lease = %+v, want %+v", res.Lease, want)
	}
	var types []string
	for _, e := range p.batches[len(p.batches)-1].Events {
		types = append(types, e.Type)
	}
	if w := []string{model.EvTicketUpdated, model.EvLeaseReleased, model.EvLeaseAcquired}; !slices.Equal(types, w) {
		t.Fatalf("events %v, want %v", types, w)
	}
	must0(t, tn.Read(func(s *State) error {
		l := s.leases[n(a)]
		if l == nil || l.Holder != "alice" || s.statusName(l.StatusID) != "in_progress" || !s.leased.Contains(n(a)) {
			t.Fatalf("lease after hold: %+v", l)
		}
		return nil
	}))

	// Same status: a no-op that keeps the lease untouched.
	if res := must(advanceHold(t, tn, alice, a, "in_progress")); res.Version != 2 || res.Lease == nil || !res.Lease.ExpiresAt.Equal(want.ExpiresAt) {
		t.Fatalf("hold no-op: %+v", res)
	}

	// Only the holder may hold: not another writer, not an admin.
	for _, who := range []model.Actor{bob, admin} {
		if _, err := advanceHold(t, tn, who, a, "in_review"); code(err) != model.CodeLeaseHeld {
			t.Fatalf("%s holding alice's lease: %v", who.Name, err)
		}
	}
	// A finished status can't be held.
	if _, err := advanceHold(t, tn, alice, a, "done"); code(err) != model.CodeInvalid {
		t.Fatalf("hold into done: %v", err)
	}
	// A plain advance still releases; then there's nothing to hold.
	if res := must(advance(t, tn, alice, a, "in_review")); res.Lease != nil {
		t.Fatalf("plain advance returned a lease: %+v", res)
	}
	_, err := advanceHold(t, tn, alice, a, "todo")
	if me, ok := err.(*model.Error); !ok || me.Code != model.CodeInvalid || me.Hint != "you don't hold "+a+"; claim it instead" {
		t.Fatalf("hold without a lease: %v", err)
	}

	// Readiness isn't rechecked: the holder of a ticket that became blocked
	// while they worked it keeps it as it moves.
	d := create(t, tn, CreateInput{Title: "D"})
	claimIDs(t, tn, alice, d)
	must(do(t, tn, alice, func(tx *Tx) (*WriteResult, error) {
		return tx.Update(n(d), &UpdateInput{AddDeps: []string{a}})
	}))
	if res := must(advanceHold(t, tn, alice, d, "in_progress")); res.Lease == nil || res.Lease.Status != "in_progress" {
		t.Fatalf("hold of a blocked ticket: %+v", res)
	}
}

// No window: while one agent hold-advances its tickets into a queue, another
// agent claiming from that queue never gets one of them.
func TestAdvanceHoldRace(t *testing.T) {
	tn, _, _ := newTenant(t)
	const count = MaxClaimIDs
	var ids []string
	for i := 0; i < count; i++ {
		ids = append(ids, create(t, tn, CreateInput{Title: fmt.Sprint(i)}))
	}
	claimIDs(t, tn, alice, ids...)
	done := make(chan struct{})
	var stolen []string
	go func() {
		defer close(done)
		for i := 0; i < 4*count; i++ {
			if v := claim(t, tn, bob, ClaimInput{Status: "in_review"}); v != nil {
				stolen = append(stolen, v.ID)
			}
		}
	}()
	for _, id := range ids {
		must(advanceHold(t, tn, alice, id, "in_review"))
	}
	<-done
	if len(stolen) > 0 {
		t.Fatalf("bob claimed held tickets: %v", stolen)
	}
	must0(t, tn.Read(func(s *State) error {
		for _, id := range ids {
			if l := s.leases[n(id)]; l == nil || l.Holder != "alice" {
				t.Fatalf("%s lease: %+v", id, l)
			}
		}
		return nil
	}))
}

// In a batch, the next op already sees the held lease.
func TestBatchAdvanceHold(t *testing.T) {
	tn, _, _ := newTenant(t)
	a := create(t, tn, CreateInput{Title: "A"})
	claimIDs(t, tn, alice, a)
	var ops []BatchOp
	must0(t, json.Unmarshal([]byte(`[
		{"op":"advance","id":"`+a+`","to":"in_progress","hold":true},
		{"op":"advance","id":"`+a+`","to":"in_review","hold":true}
	]`), &ops))
	res := must(do(t, tn, alice, func(tx *Tx) (*BatchResult, error) { return tx.Batch(ops) }))
	if l := res.Results[1].(*WriteResult).Lease; l == nil || l.Status != "in_review" || l.Holder != "alice" {
		t.Fatalf("batch hold: %+v", res.Results[1])
	}
}
