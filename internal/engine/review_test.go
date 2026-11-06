package engine

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestPriorityCursorOutOfRangeIsInvalid(t *testing.T) {
	tn, _, _ := newTenant(t)
	create(t, tn, CreateInput{Title: "a"})
	for _, c := range []string{"-1.0", "4.0", "99.1", "x.1", "1"} {
		err := tn.Read(func(s *State) error {
			_, err := s.Run(&Query{Order: "priority", Cursor: c})
			return err
		})
		if code(err) != "invalid" {
			t.Fatalf("cursor %q: want invalid, got %v", c, err)
		}
	}
}

func TestSetStatusesKeepsReadyInTodo(t *testing.T) {
	tn, _, _ := newTenant(t)
	in := []StatusInput{
		{Name: "backlog", Category: "todo"},
		{Name: "todo", Category: "active"}, // the ready status, moved out of todo
		{Name: "in_progress", Category: "active"},
		{Name: "in_review", Category: "active", Position: 1},
		{Name: "done", Category: "done"},
		{Name: "cancelled", Category: "cancelled"},
	}
	_, err := do(t, tn, admin, func(tx *Tx) (any, error) { return tx.SetStatuses(in) })
	if code(err) != "invalid" {
		t.Fatalf("want invalid, got %v", err)
	}
}

func TestIdempotencyGCExpiresOldestOnly(t *testing.T) {
	tn, _, c := newTenant(t)
	fn := func(tx *Tx) (any, error) { return tx.Create(&CreateInput{Title: "x"}) }
	for i := range 5 {
		must(tn.Do(context.Background(), alice, fmt.Sprint("old", i), fn))
	}
	c.add(idemTTL - time.Minute)
	must(tn.Do(context.Background(), alice, "fresh", fn))
	c.add(2 * time.Minute) // old keys expired, fresh one not
	must(tn.Do(context.Background(), alice, "trigger", fn))

	tn.mu.RLock()
	_, oldKept := tn.idm["alice\x00old0"]
	_, freshKept := tn.idm["alice\x00fresh"]
	qlen := len(tn.idq)
	tn.mu.RUnlock()
	if oldKept || !freshKept || qlen != 2 {
		t.Fatalf("old kept=%v fresh kept=%v queue=%d", oldKept, freshKept, qlen)
	}
	// An expired key runs again (and is re-recorded) rather than replaying.
	r := must(tn.Do(context.Background(), alice, "old0", fn))
	if r.Replay != nil {
		t.Fatal("expired key replayed")
	}
	r = must(tn.Do(context.Background(), alice, "old0", fn))
	if r.Replay == nil {
		t.Fatal("re-recorded key did not replay")
	}
}

type failingIdem struct{ memPersist }

func (*failingIdem) LookupIdem(context.Context, string) (IdemRecord, bool, error) {
	return IdemRecord{}, false, fmt.Errorf("disk unreadable")
}

// A failed lookup of an evicted key must not re-run the command.
func TestIdempotencyLookupErrorFailsCommand(t *testing.T) {
	p := &failingIdem{}
	tn := Open("w", NewState(NewSnapshot()), p, Options{IdemCap: 1})
	t.Cleanup(tn.Close)
	fn := func(tx *Tx) (any, error) { return tx.Create(&CreateInput{Title: "x"}) }
	must(tn.Do(context.Background(), alice, "a", fn))
	must(tn.Do(context.Background(), alice, "b", fn)) // evicts "a"
	_, err := tn.Do(context.Background(), alice, "a", fn)
	if code(err) != "unavailable" {
		t.Fatalf("want unavailable, got %v", err)
	}
	var count uint64
	_ = tn.Read(func(s *State) error { count = s.Count(); return nil })
	if count != 2 {
		t.Fatalf("command re-ran: count = %d", count)
	}
}
