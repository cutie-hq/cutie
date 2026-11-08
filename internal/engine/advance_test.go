package engine

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

func advance(t *testing.T, tn *Tenant, a model.Actor, id, to string) (*WriteResult, error) {
	t.Helper()
	return do(t, tn, a, func(tx *Tx) (*WriteResult, error) { return tx.Advance(n(id), to, nil) })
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
