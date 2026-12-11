package engine

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

// Batch is a group-committed set of changes from one or more commands.
type Batch struct {
	Events   []model.Event
	Comments []model.Comment
	Tickets  []*model.Ticket // upserts (immutable snapshots)
	Deleted  []uint32        // deleted tickets (and rolled-back creates): row and comments go
	// DeletedComments are comment ids removed by comment.deleted. The store
	// applies them after inserting Comments, so an add and a delete in one
	// group commit leave no row.
	DeletedComments []uint64
	// Attachments are added attachment rows; RemovedAttachments are ids
	// removed by attachment.removed, applied after the inserts (like
	// comments). A deleted ticket's attachments go with Deleted.
	Attachments        []AttachmentRow
	RemovedAttachments []uint64
	Leases             map[uint32]*model.Lease // nil = delete
	// Projects are upserts of projects created or changed (a ticket create
	// bumps its project's NextNum); DeletedProjects are removed.
	Projects        []model.Project
	DeletedProjects []uint16
	// Members are upserts of principals whose membership changed.
	Members []Member
	// Agents are agent identities given an avatar (never changed after).
	Agents []AgentAvatar
	// Hooks are upserts of hooks created or changed; DeletedHooks are
	// removed (with their secret and status rows). HookSecrets and
	// HookStatus are side-table writes, nil = delete: no event, like Idem.
	Hooks         []Hook
	DeletedHooks  []string
	HookSecrets   map[string]*HookSecret
	HookStatus    map[string]*HookStatus
	NewLabels     []Label
	Statuses      bool
	StatusList    []model.Status
	SettingsDirty bool
	Settings      Settings
	Idem          []IdemRecord
	LastSeq       uint64
	NextCommentID uint64
	// NextAttachmentID is meaningful only when Attachments is non-empty:
	// the store writes it then and only then.
	NextAttachmentID uint64

	dirtyT    map[uint32]struct{}
	dirtyL    map[uint32]struct{}
	dirtyP    map[uint16]struct{}
	dirtyM    map[string]struct{}
	dirtyA    map[AgentKey]struct{}
	dirtyH    map[string]struct{}
	dirtyHK   map[string]struct{}
	dirtyHS   map[string]struct{}
	newLabels []uint32
}

// AttachmentRow is an attachment and its ticket, as the store keeps it.
type AttachmentRow struct {
	N uint32
	model.Attachment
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

// IdemStore looks up a persisted idempotency record. A Persister that
// implements it lets the tenant cap the in-memory cache: keys evicted from
// memory are still honoured from disk for the full TTL.
type IdemStore interface {
	LookupIdem(ctx context.Context, key string) (IdemRecord, bool, error)
}

// Observer receives commit timings (metrics). Optional.
type Observer interface {
	ObserveCommit(cmds, events int, d time.Duration, err error)
}

// ErrClosed is returned when a tenant has shut down or been poisoned.
var ErrClosed = model.Errf(model.CodeUnavailable, "workspace is reloading; retry")

// DefaultIdemCap is the default bound on in-memory idempotency records.
const DefaultIdemCap = 50_000

const (
	maxDrain = 256
	idemTTL  = 24 * time.Hour
)

// SystemActor is the server acting on its own: lease expiry and the
// load-time membership sync. Its events carry actor "system".
var SystemActor = model.Actor{Name: "system", Scope: model.ScopeAdmin}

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
	idq []idemRef // idm keys in insertion (= time) order, for O(expired) GC
	// idemCap bounds idm; once anything is evicted (idemEvicted), misses
	// are checked against idemDB before running the command.
	idemCap     int
	idemEvicted bool
	idemDB      IdemStore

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

type idemRef struct {
	key string
	at  time.Time
}

type Options struct {
	Publisher Publisher
	Observer  Observer
	Now       func() time.Time
	Idem      []IdemRecord // recent idempotency records loaded from disk
	IdemCap   int          // max idempotency records held in memory (default 50k)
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
	t.idemCap = o.IdemCap
	if t.idemCap <= 0 {
		t.idemCap = DefaultIdemCap
	}
	t.idemDB, _ = p.(IdemStore)
	recs := append([]IdemRecord(nil), o.Idem...)
	sort.Slice(recs, func(i, j int) bool { return recs[i].At.Before(recs[j].At) })
	for _, r := range recs {
		t.idm[r.Key] = r
		t.idq = append(t.idq, idemRef{r.Key, r.At})
	}
	t.trimIdem()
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

// PoisonCause is the commit error that poisoned the tenant (nil if healthy).
func (t *Tenant) PoisonCause() error {
	if p := t.poisoned.Load(); p != nil {
		return *p
	}
	return nil
}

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
// commits them as one transaction, then publishes, drops expired
// idempotency keys and acks.
func (t *Tenant) process(cmds []*command) {
	start := time.Now()
	now := t.now()
	b := &Batch{dirtyT: map[uint32]struct{}{}, dirtyL: map[uint32]struct{}{}, dirtyP: map[uint16]struct{}{}, dirtyM: map[string]struct{}{}}
	outs := make([]pending, 0, len(cmds))

	// Keys evicted from memory are looked up on disk before taking the
	// write lock. Only this goroutine writes idm and the store, so the
	// answer can't change before the commands run.
	var disk map[string]IdemRecord
	var diskErr map[string]error
	if t.idemEvicted && t.idemDB != nil {
		for _, c := range cmds {
			if c.idemKey == "" {
				continue
			}
			k := idemKey(c)
			if _, ok := t.idm[k]; ok {
				continue
			}
			r, ok, err := t.idemDB.LookupIdem(context.Background(), k)
			switch {
			case err != nil:
				// Unknown is not "unseen": running it could duplicate a write.
				if diskErr == nil {
					diskErr = map[string]error{}
				}
				diskErr[k] = model.Errf(model.CodeUnavailable, "idempotency lookup failed; retry")
			case ok:
				if disk == nil {
					disk = map[string]IdemRecord{}
				}
				disk[k] = r
			}
		}
	}

	t.mu.Lock()
	st := t.st
	{
		tx := newTx(st, SystemActor, now)
		if tx.ExpireLeases() > 0 {
			tx.mergeInto(b)
		}
	}
	for _, c := range cmds {
		if c.idemKey != "" {
			r, ok := t.idm[idemKey(c)]
			if !ok {
				if err := diskErr[idemKey(c)]; err != nil {
					outs = append(outs, pending{c, cmdOut{err: err}})
					continue
				}
				r, ok = disk[idemKey(c)]
			}
			if ok && now.Sub(r.At) < idemTTL {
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
				t.idq = append(t.idq, idemRef{rec.Key, now})
				b.Idem = append(b.Idem, rec)
			}
		}
		outs = append(outs, pending{c, cmdOut{res: Result{Value: v}}})
	}
	t.trimIdem()
	// A hook status write (the deliverer's cursor) carries no event but
	// still commits, folded into whatever else this batch holds.
	empty := len(b.Events) == 0 && len(b.Idem) == 0 && len(b.dirtyHS) == 0 && len(b.dirtyHK) == 0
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
		// Keep the real cause for the operator; clients only see unavailable.
		t.poisoned.Store(&err)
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
	// Publish before acking, so a write its caller has seen succeed is
	// already on the change feed (and the hub's cursor).
	if t.pub != nil && len(b.Events) > 0 {
		t.pub.Publish(b.Events)
	}
	// Expire idempotency keys before acking, so a caller whose write
	// returned sees them gone.
	t.gcIdem(now)
	for _, p := range outs {
		p.c.done <- p.out
	}
}

func idemKey(c *command) string { return c.actor.Name + "\x00" + c.idemKey }

// trimIdem evicts the oldest records beyond idemCap. Writer goroutine only.
func (t *Tenant) trimIdem() {
	i := 0
	for ; len(t.idm) > t.idemCap && i < len(t.idq); i++ {
		if r, ok := t.idm[t.idq[i].key]; ok && r.At.Equal(t.idq[i].at) {
			delete(t.idm, t.idq[i].key)
			t.idemEvicted = true
		}
	}
	t.idq = t.idq[i:]
}

// gcIdem drops expired idempotency records from the head of the FIFO.
// Cost is proportional to the number expired, not the number held.
func (t *Tenant) gcIdem(now time.Time) {
	if len(t.idq) == 0 || now.Sub(t.idq[0].at) < idemTTL {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	i := 0
	for ; i < len(t.idq) && now.Sub(t.idq[i].at) >= idemTTL; i++ {
		// A key re-recorded after expiry has a newer entry later in the queue.
		if r, ok := t.idm[t.idq[i].key]; ok && r.At.Equal(t.idq[i].at) {
			delete(t.idm, t.idq[i].key)
		}
	}
	t.idq = t.idq[i:]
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
	for id := range b.dirtyP {
		if p := st.project(id); p != nil {
			b.Projects = append(b.Projects, *p)
		} else {
			b.DeletedProjects = append(b.DeletedProjects, id)
		}
	}
	for p := range b.dirtyM {
		b.Members = append(b.Members, Member{Principal: p, Current: st.members[p]})
	}
	for k := range b.dirtyA {
		b.Agents = append(b.Agents, AgentAvatar{Principal: k.Principal, Agent: k.Agent, Avatar: st.agents[k]})
	}
	for id := range b.dirtyH {
		if h := st.hooks[id]; h != nil {
			b.Hooks = append(b.Hooks, *h)
		} else {
			b.DeletedHooks = append(b.DeletedHooks, id)
		}
	}
	if len(b.dirtyHK) > 0 {
		b.HookSecrets = make(map[string]*HookSecret, len(b.dirtyHK))
		for id := range b.dirtyHK {
			if v, ok := st.hookSecret[id]; ok {
				b.HookSecrets[id] = &v
			} else {
				b.HookSecrets[id] = nil
			}
		}
	}
	if len(b.dirtyHS) > 0 {
		b.HookStatus = make(map[string]*HookStatus, len(b.dirtyHS))
		for id := range b.dirtyHS {
			if v, ok := st.hookStatus[id]; ok {
				b.HookStatus[id] = &v
			} else {
				b.HookStatus[id] = nil
			}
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
	b.NextAttachmentID = st.nextAttach
}

// IsUnavailable reports whether err means "retry after reload".
func IsUnavailable(err error) bool {
	var me *model.Error
	return errors.As(err, &me) && me.Code == model.CodeUnavailable
}
