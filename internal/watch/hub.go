// Package watch fans committed events out to watchers. Each tenant has one
// Hub holding a ring of recent events; older cursors are served from the
// store. Watchers pull (Since + Wait), so a slow consumer never blocks the
// writer and needs no per-subscriber buffer.
package watch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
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
	closed  bool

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

// ErrClosed is returned by Wait once the workspace has been unloaded; the
// caller should return to its client, which re-polls the reopened one.
var ErrClosed = errors.New("watch: workspace unloaded")

// Close wakes every waiter with ErrClosed. Called when the workspace is
// unloaded (idle eviction, shutdown): later writes go to a new hub, so
// anyone still waiting here would otherwise sleep through them.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.closed {
		h.closed = true
		close(h.changed)
	}
}

// EventAt returns the committed event with the given seq, if it exists.
func (h *Hub) EventAt(ctx context.Context, seq uint64) (model.Event, bool, error) {
	if seq == 0 {
		return model.Event{}, false, nil
	}
	h.mu.Lock()
	if n := len(h.ring); n > 0 && h.at(0).Seq <= seq && seq <= h.at(n-1).Seq {
		lo, hi := 0, n
		for lo < hi {
			mid := (lo + hi) / 2
			if h.at(mid).Seq < seq {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		e := h.at(lo)
		h.mu.Unlock()
		return e, e.Seq == seq, nil
	}
	bf := h.backfill
	h.mu.Unlock()
	if bf == nil {
		return model.Event{}, false, nil
	}
	evs, err := bf(ctx, seq-1, 1)
	if err != nil || len(evs) == 0 || evs[0].Seq != seq {
		return model.Event{}, false, err
	}
	return evs[0], true, nil
}

// Wait blocks until an event with seq > after is committed, the hub is
// closed (ErrClosed) or ctx ends.
func (h *Hub) Wait(ctx context.Context, after uint64) error {
	for {
		h.mu.Lock()
		if h.last > after {
			h.mu.Unlock()
			return nil
		}
		if h.closed {
			h.mu.Unlock()
			return ErrClosed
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

// TypeOutcome is a pseudo-type for Filter.Types: it matches comment.added
// events that carry an outcome (T-224). The event delivered is still
// comment.added, with outcome in its data.
const TypeOutcome = "comment.outcome"

// Filter selects events by type, ticket and project.
type Filter struct {
	// Types are event types or prefixes ("lease" is lease.*), plus
	// TypeOutcome.
	Types map[string]bool
	// IDs are canonical ticket ids (AUTH-3), matched against Event.ID, so a
	// filter can name a ticket that doesn't exist yet.
	IDs map[string]bool
	// Project is a prefix: only that project's ticket events match.
	Project string
	// NotActors drops events by these principals (a team ignoring its own
	// agents' comments).
	NotActors map[string]bool
}

// Match reports whether e passes every clause of f.
//
// An outcome comment matched by TypeOutcome passes the type clause and is
// deliberately not dropped by NotActors (ids and project still apply). This
// is intentional, not a bug: a comment's outcome is its author declaring the
// stage's result, a report to whoever drives the ticket, and that driver
// (commander) shares its token with its own workers. With types
// comment.added,comment.outcome and exclude_actors me it watches everyone
// else's comments plus anyone's outcome, its workers' included, in one
// stream: its own side's comments are ignored unless they carry an outcome.
// Without TypeOutcome in Types, nothing changes.
func (f *Filter) Match(e *model.Event) bool {
	if f.Types[TypeOutcome] && e.Type == model.EvCommentAdded && hasOutcome(e.Payload) {
		return f.where(e)
	}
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
	if f.NotActors[e.Actor] {
		return false
	}
	return f.where(e)
}

// where applies the ticket and project clauses.
func (f *Filter) where(e *model.Event) bool {
	if len(f.IDs) > 0 && !f.IDs[e.ID] {
		return false
	}
	if f.Project != "" && !(len(e.ID) > len(f.Project) && e.ID[:len(f.Project)] == f.Project && e.ID[len(f.Project)] == '-') {
		return false
	}
	return true
}

// hasOutcome reports whether a comment.added payload carries an outcome.
func hasOutcome(payload json.RawMessage) bool {
	var p struct {
		Outcome string `json:"outcome"`
	}
	return json.Unmarshal(payload, &p) == nil && p.Outcome != ""
}

// CheckCursor rejects a cursor that is not part of this workspace's
// history with CodeCursorReset: one ahead of the log, or (when at is
// known) one whose event has a different timestamp. Both happen when the
// server is restored from a backup or loses commits under --sync normal;
// without the check the client would silently skip or misapply events.
// Outbound hooks run it against their high-water mark (T-101).
func CheckCursor(ctx context.Context, h *Hub, since uint64, at time.Time) error {
	if since == 0 {
		return nil
	}
	reset := func(why string) error {
		return model.Errf(model.CodeCursorReset, "cursor %d %s", since, why).
			WithHint("the server's history changed (restored from backup?); discard local state and resync from cursor 0")
	}
	if last := h.Last(); since > last {
		return reset(fmt.Sprintf("is ahead of the server's log (last %d)", last))
	}
	if at.IsZero() {
		return nil
	}
	e, ok, err := h.EventAt(ctx, since)
	if err != nil {
		return err
	}
	if !ok || !e.TS.Equal(at) {
		return reset("refers to a different event than the one you saw")
	}
	return nil
}
