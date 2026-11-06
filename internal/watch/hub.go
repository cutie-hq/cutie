// Package watch fans committed events out to watchers. Each tenant has one
// Hub holding a ring of recent events; older cursors are served from the
// store. Watchers pull (Since + Wait), so a slow consumer never blocks the
// writer and needs no per-subscriber buffer.
package watch

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

// Backfill reads committed events with seq > after from durable storage.
type Backfill func(ctx context.Context, after uint64, limit int) ([]model.Event, error)

const DefaultRing = 10_000

type Hub struct {
	mu      sync.Mutex
	ring    []model.Event // circular; len == cap once full
	head    int           // index of oldest when full
	last    uint64        // seq of the newest committed event
	changed chan struct{} // closed and replaced on every publish

	backfill Backfill
	watchers atomic.Int64
}

// New creates a hub whose cursor starts at last (the tenant's committed seq).
func New(last uint64, size int, bf Backfill) *Hub {
	if size <= 0 {
		size = DefaultRing
	}
	return &Hub{ring: make([]model.Event, 0, size), last: last, changed: make(chan struct{}), backfill: bf}
}

// SetBackfill swaps the storage reader (after a tenant reload).
func (h *Hub) SetBackfill(bf Backfill) {
	h.mu.Lock()
	h.backfill = bf
	h.mu.Unlock()
}

// Publish appends committed events (implements engine.Publisher).
func (h *Hub) Publish(evs []model.Event) {
	h.mu.Lock()
	for _, e := range evs {
		if len(h.ring) < cap(h.ring) {
			h.ring = append(h.ring, e)
		} else {
			h.ring[h.head] = e
			h.head = (h.head + 1) % len(h.ring)
		}
		h.last = e.Seq
	}
	close(h.changed)
	h.changed = make(chan struct{})
	h.mu.Unlock()
}

// Last returns the newest committed cursor.
func (h *Hub) Last() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.last
}

func (h *Hub) at(i int) model.Event { return h.ring[(h.head+i)%len(h.ring)] }

// Since returns up to limit committed events with seq > after.
func (h *Hub) Since(ctx context.Context, after uint64, limit int) ([]model.Event, error) {
	h.mu.Lock()
	if after >= h.last {
		h.mu.Unlock()
		return nil, nil
	}
	if len(h.ring) > 0 && h.at(0).Seq <= after+1 {
		// Ring covers the cursor: binary search the start.
		lo, hi := 0, len(h.ring)
		for lo < hi {
			mid := (lo + hi) / 2
			if h.at(mid).Seq <= after {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		out := make([]model.Event, 0, min(limit, len(h.ring)-lo))
		for i := lo; i < len(h.ring) && len(out) < limit; i++ {
			out = append(out, h.at(i))
		}
		h.mu.Unlock()
		return out, nil
	}
	bf := h.backfill
	h.mu.Unlock()
	if bf == nil {
		return nil, nil
	}
	return bf(ctx, after, limit)
}

// Wait blocks until an event with seq > after is committed or ctx ends.
func (h *Hub) Wait(ctx context.Context, after uint64) error {
	for {
		h.mu.Lock()
		if h.last > after {
			h.mu.Unlock()
			return nil
		}
		ch := h.changed
		h.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Watching tracks active long-lived watchers (prevents idle eviction).
func (h *Hub) Watching(delta int64) { h.watchers.Add(delta) }

func (h *Hub) Watchers() int64 { return h.watchers.Load() }

// Filter selects events by type and ticket.
type Filter struct {
	Types   map[string]bool
	Tickets map[uint32]bool
}

func (f *Filter) Match(e *model.Event) bool {
	if len(f.Types) > 0 && !f.Types[e.Type] {
		// Allow prefix match: "lease" matches lease.*.
		ok := false
		for t := range f.Types {
			if len(e.Type) > len(t) && e.Type[:len(t)] == t && e.Type[len(t)] == '.' {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if len(f.Tickets) > 0 && !f.Tickets[e.Ticket] {
		return false
	}
	return true
}
