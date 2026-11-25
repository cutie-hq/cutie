// Package tenant manages the set of open workspaces on this node: lazy
// open, reload after a poisoned commit, and idle eviction.
package tenant

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/engine"
	"github.com/brendanstennett/quick-ticket/internal/model"
	"github.com/brendanstennett/quick-ticket/internal/store"
	"github.com/brendanstennett/quick-ticket/internal/watch"
)

// Handle is an open workspace.
type Handle struct {
	ID     string
	Tenant *engine.Tenant
	DB     *store.DB
	Hub    *watch.Hub
}

type entry struct {
	ready chan struct{}
	h     *Handle
	err   error
	hub   *watch.Hub // survives reloads so watchers keep their cursor
}

type Registry struct {
	dir      string
	path     func(id string) string
	sync     store.Sync
	observer engine.Observer
	log      *slog.Logger
	idle     time.Duration
	onLoad   func(ctx context.Context, h *Handle) error

	mu      sync.Mutex
	entries map[string]*entry
	stop    chan struct{}
	done    chan struct{}
}

type Options struct {
	Observer engine.Observer
	Logger   *slog.Logger
	IdleTTL  time.Duration // default 30m
	Sync     store.Sync    // default full
	// Path, when set, maps a workspace id to its database file instead of
	// <data>/tenants/<id>.db; "" means no such workspace. A local daemon uses
	// it to serve one local board (.qt/db) and nothing else.
	Path func(id string) string
	// OnLoad runs once each time a workspace is opened (first use, or a
	// reload after a poisoned commit), before the handle is handed out.
	// The membership sync uses it (T-129). An error is logged; the
	// workspace still opens.
	OnLoad func(ctx context.Context, h *Handle) error
}

func NewRegistry(dataDir string, o Options) (*Registry, error) {
	dir := filepath.Join(dataDir, "tenants")
	if o.Path == nil {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, err
		}
	}
	r := &Registry{dir: dir, path: o.Path, sync: o.Sync, observer: o.Observer, log: o.Logger, idle: o.IdleTTL, onLoad: o.OnLoad,
		entries: map[string]*entry{}, stop: make(chan struct{}), done: make(chan struct{})}
	if r.log == nil {
		r.log = slog.Default()
	}
	if r.idle == 0 {
		r.idle = 30 * time.Minute
	}
	go r.evictLoop()
	return r, nil
}

// Path returns the database path for a workspace id ("" if it has none).
func (r *Registry) Path(id string) string {
	if r.path != nil {
		return r.path(id)
	}
	return filepath.Join(r.dir, id+".db")
}

// Get returns the open workspace, opening (or reloading) it if needed.
func (r *Registry) Get(ctx context.Context, id string) (*Handle, error) {
	for attempt := 0; attempt < 3; attempt++ {
		r.mu.Lock()
		e := r.entries[id]
		if e == nil {
			e = &entry{ready: make(chan struct{})}
			r.entries[id] = e
			r.mu.Unlock()
			e.h, e.err = r.open(id, nil)
			if e.err == nil {
				e.hub = e.h.Hub
			}
			close(e.ready)
			if e.err != nil {
				r.mu.Lock()
				delete(r.entries, id)
				r.mu.Unlock()
			}
		} else {
			r.mu.Unlock()
		}
		select {
		case <-e.ready:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if e.err != nil {
			return nil, e.err
		}
		if !e.h.Tenant.Poisoned() {
			return e.h, nil
		}
		r.reload(id, e)
	}
	return nil, engine.ErrClosed
}

// reload replaces a poisoned tenant with a fresh one loaded from disk.
func (r *Registry) reload(id string, old *entry) {
	r.mu.Lock()
	if r.entries[id] != old {
		r.mu.Unlock()
		return // someone else already reloaded
	}
	ne := &entry{ready: make(chan struct{}), hub: old.hub}
	r.entries[id] = ne
	r.mu.Unlock()

	r.log.Warn("reloading poisoned workspace", "workspace", id, "commit_err", old.h.Tenant.PoisonCause())
	old.h.Tenant.Close()
	old.h.DB.Close()
	ne.h, ne.err = r.open(id, old.hub)
	close(ne.ready)
	if ne.err != nil {
		r.log.Error("reload failed", "workspace", id, "err", ne.err)
		r.mu.Lock()
		delete(r.entries, id)
		r.mu.Unlock()
	}
}

func (r *Registry) open(id string, hub *watch.Hub) (*Handle, error) {
	start := time.Now()
	path := r.Path(id)
	if path == "" {
		return nil, model.NotFound("workspace %q not found", id)
	}
	db, err := store.OpenSync(path, r.sync)
	if err != nil {
		return nil, err
	}
	snap, idem, err := db.Load()
	if err != nil {
		db.Close()
		return nil, err
	}
	if hub == nil {
		hub = watch.New(snap.LastSeq, 0, db.EventsSince)
	} else {
		hub.SetBackfill(db.EventsSince)
	}
	t := engine.Open(id, engine.NewState(snap), db, engine.Options{Publisher: hub, Observer: r.observer, Idem: idem})
	r.log.Info("workspace opened", "workspace", id, "tickets", len(snap.Tickets), "seq", snap.LastSeq, "took", time.Since(start))
	h := &Handle{ID: id, Tenant: t, DB: db, Hub: hub}
	if r.onLoad != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := r.onLoad(ctx, h)
		cancel()
		if err != nil {
			r.log.Error("workspace load hook failed", "workspace", id, "err", err)
		}
	}
	return h, nil
}

func (r *Registry) evictLoop() {
	defer close(r.done)
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-r.stop:
			return
		case <-tick.C:
			r.evictIdle()
		}
	}
}

func (r *Registry) evictIdle() {
	r.mu.Lock()
	var victims []*Handle
	for id, e := range r.entries {
		select {
		case <-e.ready:
		default:
			continue
		}
		if e.h == nil || e.hub.Watchers() > 0 || time.Since(e.h.Tenant.LastUsed()) < r.idle {
			continue
		}
		delete(r.entries, id)
		victims = append(victims, e.h)
	}
	r.mu.Unlock()
	for _, h := range victims {
		r.closeHandle(h)
		r.log.Info("workspace evicted (idle)", "workspace", h.ID)
	}
}

// closeHandle unloads a workspace for good (eviction, shutdown). Not used
// for poison reloads, which keep the hub so watchers keep their cursor.
func (r *Registry) closeHandle(h *Handle) {
	h.Tenant.Close()
	h.Hub.Close()
	if err := h.DB.Checkpoint(); err != nil {
		r.log.Warn("checkpoint failed", "workspace", h.ID, "err", err)
	}
	h.DB.Close()
}

// Close shuts every workspace down cleanly.
func (r *Registry) Close() {
	close(r.stop)
	<-r.done
	r.mu.Lock()
	entries := r.entries
	r.entries = map[string]*entry{}
	r.mu.Unlock()
	for _, e := range entries {
		<-e.ready
		if e.h != nil {
			r.closeHandle(e.h)
		}
	}
}

// ForEach calls fn for every open workspace.
func (r *Registry) ForEach(fn func(h *Handle)) {
	r.mu.Lock()
	var hs []*Handle
	for _, e := range r.entries {
		select {
		case <-e.ready:
			if e.h != nil {
				hs = append(hs, e.h)
			}
		default:
		}
	}
	r.mu.Unlock()
	for _, h := range hs {
		fn(h)
	}
}

// Open returns the number of open workspaces.
func (r *Registry) Open() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.entries)
}

// IsNotFound reports a model not_found error.
func IsNotFound(err error) bool {
	var me *model.Error
	return errors.As(err, &me) && me.Code == model.CodeNotFound
}
