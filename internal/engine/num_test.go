package engine

import (
	"encoding/json"
	"testing"

	"github.com/cutie-hq/cutie/internal/model"
)

// An explicit create num (admin only, for imports that keep their source's
// numbers) is at least the project's next, leaves a gap, and moves the next
// past it; replay reproduces the numbering (T-238).
func TestCreateNum(t *testing.T) {
	tn, p, _ := newTenant(t)
	num := func(v uint32) *uint32 { return &v }
	mk := func(a model.Actor, in CreateInput) (*WriteResult, error) {
		return do(t, tn, a, func(tx *Tx) (*WriteResult, error) { return tx.Create(&in) })
	}
	if _, err := mk(alice, CreateInput{Title: "x", Num: num(5)}); code(err) != model.CodeForbidden {
		t.Fatalf("write scope: %v", err)
	}
	if r := must(mk(admin, CreateInput{Title: "first", Num: num(1)})); r.ID != "T-1" {
		t.Fatalf("the next itself: %s", r.ID)
	}
	if r := must(mk(admin, CreateInput{Title: "gap", Num: num(7)})); r.ID != "T-7" {
		t.Fatalf("after a gap: %s", r.ID)
	}
	for _, v := range []uint32{1, 6} { // taken, and a skipped number below the next
		if _, err := mk(admin, CreateInput{Title: "x", Num: num(v)}); code(err) != model.CodeInvalid {
			t.Fatalf("num %d below the next: %v", v, err)
		}
	}
	if _, err := mk(admin, CreateInput{Title: "x", Num: num(MaxNum + 1)}); code(err) != model.CodeInvalid {
		t.Fatalf("num over the cap: %v", err)
	}
	if r := must(mk(alice, CreateInput{Title: "plain"})); r.ID != "T-8" {
		t.Fatalf("plain create after num 7: %s", r.ID)
	}
	// In a batch, a later op names the explicit number by its id.
	b := must(do(t, tn, admin, func(tx *Tx) (*BatchResult, error) {
		return tx.Batch([]BatchOp{
			{Op: "create", Create: &CreateInput{Title: "dep", Num: num(20)}},
			{Op: "create", Create: &CreateInput{Title: "child", Num: num(21), Parent: "T-20", DependsOn: []string{"T-20"}}},
		})
	}))
	if b.Results[1].(*WriteResult).ID != "T-21" {
		t.Fatalf("batch: %+v", b.Results)
	}

	rp := NewReplayer()
	for _, b := range p.batches {
		for _, e := range b.Events {
			if err := rp.Apply(e); err != nil {
				t.Fatal(err)
			}
		}
	}
	replayed, _ := json.Marshal(rp.State().Snapshot())
	if live := snapshotJSON(t, tn); string(replayed) != live {
		t.Fatalf("replay differs:\nlive     %s\nreplayed %s", live, replayed)
	}
	if id := must(do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Create(&CreateInput{Title: "next"}) })).ID; id != "T-22" {
		t.Fatalf("next after the batch: %s", id)
	}
}
