package watch

import (
	"context"
	"testing"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

func evs(from, to uint64) []model.Event {
	var out []model.Event
	for s := from; s <= to; s++ {
		out = append(out, model.Event{Seq: s, Type: "ticket.updated"})
	}
	return out
}

func seqs(es []model.Event) []uint64 {
	out := make([]uint64, len(es))
	for i, e := range es {
		out[i] = e.Seq
	}
	return out
}

func TestSinceAcrossRingWrapAndBackfill(t *testing.T) {
	var bfAfter uint64
	bf := func(_ context.Context, after uint64, limit int) ([]model.Event, error) {
		bfAfter = after
		return evs(after+1, min(after+uint64(limit), 3)), nil // pretend 1..3 are on disk only
	}
	h := New(0, 4, bf)
	ctx := context.Background()
	h.Publish(evs(1, 3))
	h.Publish(evs(4, 9)) // ring size 4 wraps: holds 6..9
	if h.Last() != 9 {
		t.Fatalf("last = %d", h.Last())
	}
	got, _ := h.Since(ctx, 6, 100)
	if want := []uint64{7, 8, 9}; !equal(seqs(got), want) {
		t.Fatalf("Since(6) = %v, want %v", seqs(got), want)
	}
	got, _ = h.Since(ctx, 5, 2)
	if want := []uint64{6, 7}; !equal(seqs(got), want) {
		t.Fatalf("Since(5,2) = %v, want %v", seqs(got), want)
	}
	// Cursor older than the ring goes to storage.
	got, _ = h.Since(ctx, 1, 100)
	if bfAfter != 1 || !equal(seqs(got), []uint64{2, 3}) {
		t.Fatalf("backfill after=%d got %v", bfAfter, seqs(got))
	}
	if got, _ := h.Since(ctx, 9, 100); len(got) != 0 {
		t.Fatalf("caught-up cursor returned %v", seqs(got))
	}
}

func TestWaitWakesOnPublish(t *testing.T) {
	h := New(5, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	go func() {
		time.Sleep(20 * time.Millisecond)
		h.Publish(evs(6, 6))
	}()
	if err := h.Wait(ctx, 5); err != nil {
		t.Fatalf("wait: %v", err)
	}
	short, c2 := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer c2()
	if err := h.Wait(short, 6); err == nil {
		t.Fatal("wait returned without a new event")
	}
}

func TestFilterProject(t *testing.T) {
	f := &Filter{Project: "AUTH"}
	for id, want := range map[string]bool{"AUTH-3": true, "AUTHX-3": false, "AU-3": false, "T-3": false, "": false} {
		if got := f.Match(&model.Event{Type: "ticket.updated", ID: id}); got != want {
			t.Errorf("%q = %v, want %v", id, got, want)
		}
	}
}

func TestFilterPrefix(t *testing.T) {
	f := &Filter{Types: map[string]bool{"lease": true}, IDs: map[string]bool{"T-3": true}}
	for _, c := range []struct {
		typ  string
		id   string
		want bool
	}{
		{"lease.acquired", "T-3", true},
		{"lease", "T-3", true},
		{"leases.x", "T-3", false},
		{"ticket.updated", "T-3", false},
		{"lease.expired", "T-4", false},
		{"lease.expired", "AUTH-3", false},
	} {
		if got := f.Match(&model.Event{Type: c.typ, ID: c.id}); got != c.want {
			t.Errorf("%s/%s = %v", c.typ, c.id, got)
		}
	}
}

func equal(a, b []uint64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
