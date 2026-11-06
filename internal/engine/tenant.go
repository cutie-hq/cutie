package engine

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

// Batch is a group-committed set of changes from one or more commands.
type Batch struct {
	Events        []model.Event
	Comments      []model.Comment
	Tickets       []*model.Ticket         // upserts (immutable snapshots)
	Deleted       []uint32                // rolled-back creates that must not exist
	Leases        map[uint32]*model.Lease // nil = delete
	NewLabels     []Label
	Statuses      bool
	StatusList    []model.Status
	SettingsDirty bool
	Settings      Settings
	Idem          []IdemRecord
	LastSeq       uint64
	NextCommentID uint64

	dirtyT    map[uint32]struct{}
	dirtyL    map[uint32]struct{}
	newLabels []uint32
}

type Label struct {
	ID   uint32
	Name string
}

type IdemRecord struct {
	Key  string // actor + "\x00" + client key
	Body []byte
	At   time.Time
}

// Persister durably commits a batch (one transaction).
type Persister interface {
	Commit(ctx context.Context, b *Batch) error
}

// Publisher receives committed events (watch fan-out).
type Publisher interface {
	Publish(events []model.Event)
}

// Observer receives commit timings (metrics). Optional.
type Observer interface {
	ObserveCommit(cmds, events int, d time.Duration, err error)
}

// ErrClosed is returned when a tenant has shut down or been poisoned.
var ErrClosed = model.Errf(model.CodeUnavailable, "workspace is reloading; retry")

const (
	maxDrain    = 256
	idemTTL     = 24 * time.Hour
	systemActor = "system"
)

// Result is a command outcome. Replay is set when an idempotency key
// matched a previous response; Value is then nil.
type Result struct {
	Value  any
	Replay []byte
}

type command struct {
	actor   model.Actor
	idemKey string
	fn      func(tx *Tx) (any, error)
	done    chan cmdOut
}

type cmdOut struct {
	res Result
	err error
}

// Tenant owns one workspace's state and its single writer goroutine.
type Tenant struct {
	ID  string
	mu  sync.RWMutex
	st  *State
	idm map[string]IdemRecord

	cmds     chan *command
	stop     chan struct{}
	stopped  chan struct{}
	poisoned atomic.Pointer[error]
	closed   atomic.Bool

	persist  Persister
	pub      Publisher
	obs      Observer
	now      func() time.Time
	lastUsed atomic.Int64
	commitN  atomic.Uint64 // last committed seq
}

type Options struct {
	Publisher Publisher
	Observer  Observer
	Now       func() time.Time
	Idem      []IdemRecord // recent idempotency records loaded from disk
}

// Open starts a tenant over st, persisting through p.
func Open(id string, st *State, p Persister, o Options) *Tenant {
	t := &Tenant{
		ID: id, st: st, persist: p, pub: o.Publisher, obs: o.Observer, now: o.Now,
		cmds: make(chan *command, 1024), stop: make(chan struct{}), stopped: make(chan struct{}),
		idm: map[string]IdemRecord{},
	}
	if t.now == nil {
		t.now = time.Now
	}
	for _, r := range o.Idem {
		t.idm[r.Key] = r
	}
	t.commitN.Store(st.seq)
	t.touch()
	go t.loop()
	return t
}

func (t *Tenant) touch() { t.lastUsed.Store(time.Now().UnixNano()) }

// LastUsed reports when the tenant last served a request.
func (t *Tenant) LastUsed() time.Time { return time.Unix(0, t.lastUsed.Load()) }

// CommittedSeq is the cursor of the last durable event.
func (t *Tenant) CommittedSeq() uint64 { return t.commitN.Load() }

// Poisoned reports whether a commit failed; the registry must reload.
func (t *Tenant) Poisoned() bool { return t.poisoned.Load() != nil }

// Close stops the writer. Pending and future commands fail with ErrClosed.
func (t *Tenant) Close() {
	if t.closed.CompareAndSwap(false, true) {
		close(t.stop)
	}
	<-t.stopped
}

// Do runs fn as a write command and waits for it to be durable.
func (t *Tenant) Do(ctx context.Context, actor model.Actor, idemKey string, fn func(tx *Tx) (any, error)) (Result, error) {
	if t.closed.Load() || t.Poisoned() {
		return Result{}, ErrClosed
	}
	t.touch()
	c := &command{actor: actor, idemKey: idemKey, fn: fn, done: make(chan cmdOut, 1)}
	select {
	case t.cmds <- c:
	case <-t.stop:
		return Result{}, ErrClosed
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
	// Once enqueued the command will run; wait for its outcome even if the
	// caller goes away so the writer never blocks on the reply.
	select {
	case out := <-c.done:
		return out.res, out.err
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
}

// Read runs fn under the shared read lock.
func (t *Tenant) Read(fn func(s *State) error) error {
	if t.Poisoned() {
		return ErrClosed
	}
	t.touch()
	t.mu.RLock()
	defer t.mu.RUnlock()
	return fn(t.st)
}

func (t *Tenant) loop() {
	defer close(t.stopped)
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		t.resetTimer(timer)
		select {
		case <-t.stop:
			t.drainClosed()
			return
		case c := <-t.cmds:
			batch := []*command{c}
		drain:
			for len(batch) < maxDrain {
				select {
				case c := <-t.cmds:
					batch = append(batch, c)
				default:
					break drain
				}
			}
			t.process(batch)
		case <-timer.C:
			t.process(nil)
		}
		if t.Poisoned() {
			// Keep failing commands until the registry closes us.
			for {
				select {
				case <-t.stop:
					t.drainClosed()
					return
				case c := <-t.cmds:
					c.done <- cmdOut{err: ErrClosed}
				}
			}
		}
	}
}

func (t *Tenant) drainClosed() {
	for {
		select {
		case c := <-t.cmds:
			c.done <- cmdOut{err: ErrClosed}
		default:
			return
		}
	}
}

func (t *Tenant) resetTimer(timer *time.Timer) {
	t.mu.RLock()
	exp, ok := t.st.nextExpiry()
	t.mu.RUnlock()
	d := time.Hour
	if ok {
		d = max(time.Until(time.Unix(0, exp)), time.Millisecond)
	}
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(d)
}

type pending struct {
	c   *command
	out cmdOut
}

// process applies cmds (plus any due lease expiries) under the write lock,
// commits them as one transaction, then acks and publishes.
func (t *Tenant) process(cmds []*command) {
	start := time.Now()
	now := t.now()
	b := &Batch{dirtyT: map[uint32]struct{}{}, dirtyL: map[uint32]struct{}{}}
	outs := make([]pending, 0, len(cmds))

	t.mu.Lock()
	st := t.st
	{
		tx := newTx(st, model.Actor{Name: systemActor, Scope: model.ScopeAdmin}, now)
		if tx.ExpireLeases() > 0 {
			tx.mergeInto(b)
		}
	}
	for _, c := range cmds {
		if c.idemKey != "" {
			if r, ok := t.idm[idemKey(c)]; ok && now.Sub(r.At) < idemTTL {
				outs = append(outs, pending{c, cmdOut{res: Result{Replay: r.Body}}})
				continue
			}
		}
		tx := newTx(st, c.actor, now)
		v, err := c.fn(tx)
		if err != nil {
			tx.rollback()
			outs = append(outs, pending{c, cmdOut{err: err}})
			continue
		}
		tx.mergeInto(b)
		if c.idemKey != "" {
			body, err := json.Marshal(v)
			if err == nil {
				rec := IdemRecord{Key: idemKey(c), Body: body, At: now}
				t.idm[rec.Key] = rec
				b.Idem = append(b.Idem, rec)
			}
		}
		outs = append(outs, pending{c, cmdOut{res: Result{Value: v}}})
	}
	empty := len(b.Events) == 0 && len(b.Idem) == 0
	if !empty {
		t.finalize(b)
	}
	t.mu.Unlock()

	var err error
	if !empty {
		err = t.persist.Commit(context.Background(), b)
	}
	if t.obs != nil && !empty {
		t.obs.ObserveCommit(len(cmds), len(b.Events), time.Since(start), err)
	}
	if err != nil {
		e := error(model.Errf(model.CodeUnavailable, "commit failed; workspace will reload"))
		t.poisoned.Store(&e)
		for _, p := range outs {
			if p.out.err == nil {
				p.out = cmdOut{err: ErrClosed}
			}
			p.c.done <- p.out
		}
		return
	}
	if !empty {
		t.commitN.Store(b.LastSeq)
	}
	for _, p := range outs {
		p.c.done <- p.out
	}
	if t.pub != nil && len(b.Events) > 0 {
		t.pub.Publish(b.Events)
	}
	if len(t.idm) > 4096 {
		t.gcIdem(now)
	}
}

func idemKey(c *command) string { return c.actor.Name + "\x00" + c.idemKey }

func (t *Tenant) gcIdem(now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for k, r := range t.idm {
		if now.Sub(r.At) >= idemTTL {
			delete(t.idm, k)
		}
	}
}

// finalize snapshots the dirty set into b. Caller holds the write lock.
func (t *Tenant) finalize(b *Batch) {
	st := t.st
	for n := range b.dirtyT {
		if tk := st.ticket(n); tk != nil {
			b.Tickets = append(b.Tickets, tk)
		} else {
			b.Deleted = append(b.Deleted, n)
		}
	}
	if len(b.dirtyL) > 0 {
		b.Leases = make(map[uint32]*model.Lease, len(b.dirtyL))
		for n := range b.dirtyL {
			b.Leases[n] = st.leases[n]
		}
	}
	for _, id := range b.newLabels {
		if int(id) < len(st.labelNames) {
			b.NewLabels = append(b.NewLabels, Label{ID: id, Name: st.labelNames[id]})
		}
	}
	if b.Statuses {
		b.StatusList = st.statusList()
	}
	b.Settings = st.settings
	b.LastSeq = st.seq
	b.NextCommentID = st.nextComment
}

// IsUnavailable reports whether err means "retry after reload".
func IsUnavailable(err error) bool {
	var me *model.Error
	return errors.As(err, &me) && me.Code == model.CodeUnavailable
}
