package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

var (
	alice = model.Actor{Workspace: "w", Name: "alice", Scope: model.ScopeWrite}
	bob   = model.Actor{Workspace: "w", Name: "bob", Scope: model.ScopeWrite}
	admin = model.Actor{Workspace: "w", Name: "root", Scope: model.ScopeAdmin}
)

type memPersist struct {
	mu      sync.Mutex
	batches []*Batch
	fail    bool
}

func (m *memPersist) Commit(_ context.Context, b *Batch) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return fmt.Errorf("disk on fire")
	}
	m.batches = append(m.batches, b)
	return nil
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newTenant(t *testing.T) (*Tenant, *memPersist, *clock) {
	t.Helper()
	p := &memPersist{}
	c := &clock{t: time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)}
	tn := Open("w", NewState(NewSnapshot()), p, Options{Now: c.now})
	t.Cleanup(tn.Close)
	addProject(t, tn, "T")
	return tn, p, c
}

// addProject creates a project (tests name theirs; there is no default).
func addProject(t *testing.T, tn *Tenant, prefix string) {
	t.Helper()
	must(do(t, tn, admin, func(tx *Tx) (*ProjectView, error) {
		return tx.CreateProject(&ProjectInput{Prefix: prefix, Name: prefix + " project"})
	}))
}

// projectState is a bare state with the given projects, created as events.
func projectState(prefixes ...string) *State {
	st := NewState(NewSnapshot())
	for _, p := range prefixes {
		must(newTx(st, admin, time.Now()).CreateProject(&ProjectInput{Prefix: p, Name: p}))
	}
	return st
}

func do[T any](t *testing.T, tn *Tenant, a model.Actor, fn func(tx *Tx) (T, error)) (T, error) {
	t.Helper()
	res, err := tn.Do(context.Background(), a, "", func(tx *Tx) (any, error) { return fn(tx) })
	if err != nil {
		var zero T
		return zero, err
	}
	return res.Value.(T), nil
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(fmt.Sprintf("unexpected error: %v", err))
	}
	return v
}

func code(err error) string {
	if me, ok := err.(*model.Error); ok {
		return me.Code
	}
	return fmt.Sprint(err)
}

func create(t *testing.T, tn *Tenant, in CreateInput) string {
	t.Helper()
	r := must(do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Create(&in) }))
	return r.ID
}

// n is a ticket's internal number in a single-project tenant, where it equals
// the id's number.
func n(id string) uint32 { _, v, _ := model.SplitID(id); return v }

func claim(t *testing.T, tn *Tenant, a model.Actor, in ClaimInput) *View {
	t.Helper()
	r := must(do(t, tn, a, func(tx *Tx) (*ClaimResult, error) { return tx.Claim(&in) }))
	return r.Ticket
}

func TestDependencyFlow(t *testing.T) {
	tn, _, _ := newTenant(t)
	a := create(t, tn, CreateInput{Title: "A"})
	b := create(t, tn, CreateInput{Title: "B", DependsOn: []string{a}})
	c := create(t, tn, CreateInput{Title: "C", DependsOn: []string{a, b}})

	// Only A is claimable.
	got := claim(t, tn, alice, ClaimInput{})
	if got == nil || got.ID != a {
		t.Fatalf("claim = %+v, want %s", got, a)
	}
	if v := claim(t, tn, bob, ClaimInput{}); v != nil {
		t.Fatalf("bob claimed %s; B and C should be blocked", v.ID)
	}
	res := must(do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Complete(n(a), nil) }))
	if !slices.Equal(res.Unblocked, []string{b}) {
		t.Fatalf("unblocked = %v, want [%s]", res.Unblocked, b)
	}
	if got := claim(t, tn, bob, ClaimInput{}); got == nil || got.ID != b {
		t.Fatalf("bob should get %s, got %+v", b, got)
	}
	res = must(do(t, tn, bob, func(tx *Tx) (*WriteResult, error) { return tx.Complete(n(b), nil) }))
	if !slices.Equal(res.Unblocked, []string{c}) {
		t.Fatalf("unblocked = %v, want [%s]", res.Unblocked, c)
	}
}

func TestCancelledAndSatisfiesDeps(t *testing.T) {
	tn, _, _ := newTenant(t)
	a := create(t, tn, CreateInput{Title: "A"})
	b := create(t, tn, CreateInput{Title: "B", DependsOn: []string{a}})

	// Cancelled unblocks.
	cancelled := "cancelled"
	res := must(do(t, tn, alice, func(tx *Tx) (*WriteResult, error) {
		return tx.Update(n(a), &UpdateInput{Status: &cancelled})
	}))
	if !slices.Equal(res.Unblocked, []string{b}) {
		t.Fatalf("cancel unblocked %v", res.Unblocked)
	}
	// Reopen re-blocks.
	todo := "todo"
	must(do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Update(n(a), &UpdateInput{Status: &todo}) }))
	_ = tn.Read(func(s *State) error {
		if !s.depsOpen.Contains(n(b)) {
			t.Fatal("B should be blocked again after A reopened")
		}
		return nil
	})

	// in_review satisfies deps when configured.
	sts := []StatusInput{
		{Name: "backlog", Category: "todo", Position: 0},
		{Name: "todo", Category: "todo", Position: 1},
		{Name: "in_progress", Category: "active", Position: 0},
		{Name: "in_review", Category: "active", Position: 1, SatisfiesDeps: true},
		{Name: "done", Category: "done"},
		{Name: "cancelled", Category: "cancelled"},
	}
	must(do(t, tn, admin, func(tx *Tx) ([]model.Status, error) { return tx.SetStatuses(sts) }))
	rev := "in_review"
	res = must(do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Update(n(a), &UpdateInput{Status: &rev}) }))
	if !slices.Equal(res.Unblocked, []string{b}) {
		t.Fatalf("in_review should unblock B, got %v", res.Unblocked)
	}
}

func TestCycleRejected(t *testing.T) {
	tn, _, _ := newTenant(t)
	a := create(t, tn, CreateInput{Title: "A"})
	b := create(t, tn, CreateInput{Title: "B", DependsOn: []string{a}})
	c := create(t, tn, CreateInput{Title: "C", DependsOn: []string{b}})
	_, err := do(t, tn, alice, func(tx *Tx) (*WriteResult, error) {
		return tx.Update(n(a), &UpdateInput{AddDeps: []string{c}})
	})
	if code(err) != model.CodeCycle {
		t.Fatalf("want cycle error, got %v", err)
	}
	cyc := err.(*model.Error).Extra["cycle"].([]string)
	if !slices.Equal(cyc, []string{a, c, b, a}) {
		t.Fatalf("cycle path = %v", cyc)
	}
}

func TestBatchRefsAndAtomicity(t *testing.T) {
	tn, p, _ := newTenant(t)
	var ops []BatchOp
	must0(t, json.Unmarshal([]byte(`[
		{"op":"create","ref":"$epic","title":"Auth rewrite"},
		{"op":"create","ref":"$a","parent":"$epic","title":"Token store"},
		{"op":"create","ref":"$b","parent":"$epic","title":"Session API","depends_on":["$a"]},
		{"op":"create","ref":"$c","parent":"$epic","title":"Login UI","depends_on":["$b"]},
		{"op":"comment","id":"$c","body":"needs design"}
	]`), &ops))
	res := must(do(t, tn, alice, func(tx *Tx) (*BatchResult, error) { return tx.Batch(ops) }))
	if res.Refs["$c"] != "T-4" {
		t.Fatalf("refs = %v", res.Refs)
	}
	plan := must(readPlan(tn, 1))
	if len(plan.Waves) != 3 || !slices.Equal(plan.CriticalPath, []string{"T-2", "T-3", "T-4"}) {
		t.Fatalf("plan = %+v", plan)
	}

	// A failing op rolls back the whole batch, including new labels.
	before := snapshotJSON(t, tn)
	batches := len(p.batches)
	must0(t, json.Unmarshal([]byte(`[
		{"op":"create","ref":"$x","title":"X","labels":["brand:new"]},
		{"op":"update","id":"T-2","add_depends_on":["T-4"]}
	]`), &ops))
	_, err := do(t, tn, alice, func(tx *Tx) (*BatchResult, error) { return tx.Batch(ops) })
	if code(err) != model.CodeCycle {
		t.Fatalf("want cycle, got %v", err)
	}
	if after := snapshotJSON(t, tn); after != before {
		t.Fatalf("state changed after failed batch:\n%s\n%s", before, after)
	}
	if len(p.batches) != batches {
		t.Fatal("failed batch should not be committed")
	}
}

func readPlan(tn *Tenant, root uint32) (*Plan, error) {
	var p *Plan
	err := tn.Read(func(s *State) error {
		var err error
		p, err = s.Plan(root)
		return err
	})
	return p, err
}

func must0(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func snapshotJSON(t *testing.T, tn *Tenant) string {
	var out []byte
	_ = tn.Read(func(s *State) error {
		var err error
		out, err = json.Marshal(s.Snapshot())
		return err
	})
	return string(out)
}

func TestStrictLabels(t *testing.T) {
	tn, _, _ := newTenant(t)
	create(t, tn, CreateInput{Title: "x", Labels: []string{"Type:Bug", "area:auth"}})
	on := true
	must(do(t, tn, admin, func(tx *Tx) (*SettingsView, error) { return tx.UpdateSettings(&SettingsInput{StrictLabels: &on}) }))
	_, err := do(t, tn, alice, func(tx *Tx) (*WriteResult, error) {
		return tx.Create(&CreateInput{Title: "y", Labels: []string{"type:bugs"}})
	})
	if code(err) != model.CodeUnknownLabel || err.(*model.Error).Extra["suggestion"] != "type:bug" {
		t.Fatalf("got %v", err)
	}
	// key:* filter.
	_ = tn.Read(func(s *State) error {
		r := must(s.Run(&Query{Labels: []string{"type:*"}}))
		if r.Total != 1 {
			t.Fatalf("type:* matched %d", r.Total)
		}
		return nil
	})
}

func TestCASConflict(t *testing.T) {
	tn, _, _ := newTenant(t)
	a := create(t, tn, CreateInput{Title: "A"})
	title := "A2"
	v1 := uint64(1)
	must(do(t, tn, alice, func(tx *Tx) (*WriteResult, error) {
		return tx.Update(n(a), &UpdateInput{Title: &title, IfVersion: &v1})
	}))
	_, err := do(t, tn, bob, func(tx *Tx) (*WriteResult, error) {
		return tx.Update(n(a), &UpdateInput{Title: &title, IfVersion: &v1})
	})
	if code(err) != model.CodeConflict || err.(*model.Error).Extra["current_version"] != uint64(2) {
		t.Fatalf("got %v", err)
	}
}

// TestChangedNoEcho: a write names title/body/meta in changed instead of echoing
// the text the client sent; derived values are still returned, and the
// event keeps the full value for replay.
func TestChangedNoEcho(t *testing.T) {
	tn, p, _ := newTenant(t)
	a := create(t, tn, CreateInput{Title: "A"})
	body := strings.Repeat("spec ", 400) // 2 KB
	title := "A, renamed"
	r := must(do(t, tn, alice, func(tx *Tx) (*WriteResult, error) {
		return tx.Update(n(a), &UpdateInput{Body: &body})
	}))
	if !reflect.DeepEqual(r.Changed, map[string]any{"body": true}) {
		t.Fatalf("body update changed = %v", r.Changed)
	}
	if b, _ := json.Marshal(r); len(b) > 64 {
		t.Fatalf("body update response is %d bytes: %s", len(b), b)
	}
	status, labels := "in_progress", []string{"Area:API"}
	r = must(do(t, tn, alice, func(tx *Tx) (*WriteResult, error) {
		return tx.Update(n(a), &UpdateInput{Title: &title, Status: &status, Labels: &labels})
	}))
	want := map[string]any{"title": true, "status": "in_progress", "labels": []string{"area:api"}}
	if !reflect.DeepEqual(r.Changed, want) {
		t.Fatalf("title+status update changed = %v, want %v", r.Changed, want)
	}
	res := must(do(t, tn, alice, func(tx *Tx) (*BatchResult, error) {
		return tx.Batch([]BatchOp{{Op: "update", ID: a, Update: &UpdateInput{Body: new(string)}}})
	}))
	if c := res.Results[0].(*WriteResult).Changed; !reflect.DeepEqual(c, map[string]any{"body": true}) {
		t.Fatalf("batch update changed = %v", c)
	}
	meta := json.RawMessage(`{ "spec": "` + body + `" }`)
	r = must(do(t, tn, alice, func(tx *Tx) (*WriteResult, error) {
		return tx.Update(n(a), &UpdateInput{Meta: meta})
	}))
	if !reflect.DeepEqual(r.Changed, map[string]any{"meta": true}) {
		t.Fatalf("meta update changed = %v", r.Changed)
	}
	for _, b := range p.batches {
		for _, e := range b.Events {
			var ev map[string]any
			if e.Type == model.EvTicketUpdated && json.Unmarshal(e.Payload, &ev) == nil && ev["body"] == body {
				return
			}
		}
	}
	t.Fatalf("no ticket.updated event carries the full body")
}

func TestLeaseRulesAndExpiry(t *testing.T) {
	tn, _, clk := newTenant(t)
	a := create(t, tn, CreateInput{Title: "A"})
	claim(t, tn, alice, ClaimInput{TTL: time.Minute})
	_, err := do(t, tn, bob, func(tx *Tx) (*LeaseResult, error) { return tx.Heartbeat(n(a)) })
	if code(err) != model.CodeLeaseHeld {
		t.Fatalf("bob heartbeat: %v", err)
	}
	clk.add(2 * time.Minute)
	// Any command triggers due expiries before it runs.
	got := claim(t, tn, bob, ClaimInput{})
	if got == nil || got.ID != a || got.Lease.Holder != "bob" {
		t.Fatalf("bob should reclaim expired %s, got %+v", a, got)
	}
	// Status change releases the lease and the ticket joins the next queue.
	must(do(t, tn, bob, func(tx *Tx) (*WriteResult, error) { return tx.Advance(n(a), "", nil, false) }))
	got = claim(t, tn, alice, ClaimInput{Status: "in_progress"})
	if got == nil || got.ID != a {
		t.Fatalf("alice should claim %s from in_progress, got %+v", a, got)
	}
}

// The lease window is renewed_at..expires_at: a heartbeat moves renewed_at
// (not acquired_at), the board carries it, and replay reproduces it.
func TestLeaseRenewedAt(t *testing.T) {
	tn, p, clk := newTenant(t)
	a := create(t, tn, CreateInput{Title: "A"})
	t0 := clk.now()
	claim(t, tn, alice, ClaimInput{TTL: time.Hour})
	clk.add(10 * time.Minute)
	must(do(t, tn, alice, func(tx *Tx) (*LeaseResult, error) { return tx.Heartbeat(n(a)) }))
	t1 := clk.now()

	var live string
	var bl *BoardLease
	_ = tn.Read(func(s *State) error {
		l := s.leases[n(a)]
		if !l.AcquiredAt.Equal(t0) || !l.RenewedAt.Equal(t1) || !l.ExpiresAt.Equal(t1.Add(time.Hour)) {
			t.Fatalf("lease = %+v, want acquired %v renewed %v", l, t0, t1)
		}
		for _, r := range s.Board(time.Time{}).Tickets {
			if r.N == n(a) {
				bl = r.Lease
			}
		}
		b, _ := json.Marshal(s.Snapshot())
		live = string(b)
		return nil
	})
	if bl == nil || !bl.RenewedAt.Equal(t1) || !bl.AcquiredAt.Equal(t0) {
		t.Fatalf("board lease = %+v", bl)
	}

	rp := NewReplayer()
	p.mu.Lock()
	for _, b := range p.batches {
		for _, e := range b.Events {
			if err := rp.Apply(e); err != nil {
				t.Fatal(err)
			}
		}
	}
	p.mu.Unlock()
	if b, _ := json.Marshal(rp.State().Snapshot()); string(b) != live {
		t.Fatalf("replay mismatch:\n%s\n%s", live, b)
	}
}

// A heartbeat renews by the lease's own length (the ttl it was claimed with),
// not the 5-minute default, and keeps doing so after the tenant is rebuilt
// from the log.
func TestHeartbeatKeepsLeaseLength(t *testing.T) {
	tn, p, clk := newTenant(t)
	a := create(t, tn, CreateInput{Title: "A"})
	b := create(t, tn, CreateInput{Title: "B"})
	beat := func(tn *Tenant, id string) {
		t.Helper()
		r := must(do(t, tn, alice, func(tx *Tx) (*LeaseResult, error) { return tx.Heartbeat(n(id)) }))
		if r.ID != id {
			t.Fatalf("heartbeat %s returned %s", id, r.ID)
		}
	}
	want := func(tn *Tenant, id string, d time.Duration) {
		t.Helper()
		var got time.Time
		_ = tn.Read(func(s *State) error { got = s.leases[n(id)].ExpiresAt; return nil })
		if w := clk.now().Add(d); !got.Equal(w) {
			t.Fatalf("%s expires %v, want now+%v (%v)", id, got, d, w)
		}
	}

	must(do(t, tn, alice, func(tx *Tx) (*ClaimIDsResult, error) {
		return tx.ClaimIDs(&ClaimIDsInput{IDs: []string{a}, TTL: 30 * time.Minute})
	}))
	claimIDs(t, tn, alice, b) // default length
	clk.add(2 * time.Minute)
	beat(tn, b)
	want(tn, b, DefaultLeaseTTL)
	clk.add(10 * time.Minute)
	beat(tn, a)
	want(tn, a, 30*time.Minute)
	clk.add(10 * time.Minute)
	beat(tn, a) // a renewal keeps the length
	want(tn, a, 30*time.Minute)

	// Rebuild the tenant from its log: the length survives replay.
	rp := NewReplayer()
	p.mu.Lock()
	for _, bt := range p.batches {
		for _, e := range bt.Events {
			if err := rp.Apply(e); err != nil {
				t.Fatal(err)
			}
		}
	}
	p.mu.Unlock()
	tn.Close()
	tn2 := Open("w", rp.State(), p, Options{Now: clk.now})
	t.Cleanup(tn2.Close)
	clk.add(time.Minute)
	beat(tn2, a)
	want(tn2, a, 30*time.Minute)
}

func TestClaimOrderAndConcurrency(t *testing.T) {
	tn, _, _ := newTenant(t)
	p0, p3 := 0, 3
	create(t, tn, CreateInput{Title: "low", Priority: &p3})
	urgent := create(t, tn, CreateInput{Title: "urgent", Priority: &p0})
	for i := 0; i < 200; i++ {
		create(t, tn, CreateInput{Title: fmt.Sprint(i)})
	}
	if got := claim(t, tn, alice, ClaimInput{}); got.ID != urgent {
		t.Fatalf("first claim %s, want %s", got.ID, urgent)
	}
	// 20 agents race; every ticket is claimed exactly once.
	var mu sync.Mutex
	seen := map[string]bool{}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			a := model.Actor{Name: fmt.Sprint("agent", i), Scope: model.ScopeWrite}
			for {
				res, err := tn.Do(context.Background(), a, "", func(tx *Tx) (any, error) { return tx.Claim(&ClaimInput{}) })
				if err != nil {
					t.Error(err)
					return
				}
				v := res.Value.(*ClaimResult).Ticket
				if v == nil {
					return
				}
				mu.Lock()
				if seen[v.ID] {
					t.Errorf("double claim %s", v.ID)
				}
				seen[v.ID] = true
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if len(seen) != 201 {
		t.Fatalf("claimed %d, want 201", len(seen))
	}
}

func TestIdempotency(t *testing.T) {
	tn, _, _ := newTenant(t)
	fn := func(tx *Tx) (any, error) { return tx.Create(&CreateInput{Title: "once"}) }
	r1, err := tn.Do(context.Background(), alice, "k1", fn)
	must0(t, err)
	r2, err := tn.Do(context.Background(), alice, "k1", fn)
	must0(t, err)
	if r2.Replay == nil || r1.Value.(*WriteResult).ID != "T-1" {
		t.Fatalf("expected replay, got %+v", r2)
	}
	_ = tn.Read(func(s *State) error {
		if s.Count() != 1 {
			t.Fatalf("count = %d", s.Count())
		}
		return nil
	})
}

func TestCommitFailurePoisons(t *testing.T) {
	tn, p, _ := newTenant(t)
	p.fail = true
	_, err := do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Create(&CreateInput{Title: "x"}) })
	if !IsUnavailable(err) || !tn.Poisoned() {
		t.Fatalf("want unavailable + poisoned, got %v", err)
	}
	if _, err := do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Create(&CreateInput{Title: "y"}) }); !IsUnavailable(err) {
		t.Fatalf("subsequent write: %v", err)
	}
}

// slowPub records published events after a delay, so a write acked before
// its publish shows up as missing.
// heldPub holds Publish, once armed, until the test releases it.
type heldPub struct {
	armed            atomic.Bool
	entered, release chan struct{}
	once, freed      sync.Once
}

func (p *heldPub) free() { p.freed.Do(func() { close(p.release) }) }

func (p *heldPub) Publish([]model.Event) {
	if p.armed.Load() {
		p.once.Do(func() { close(p.entered); <-p.release })
	}
}

// TestPublishBeforeAck: a write is acked only after its events are
// published, so Do can't return while Publish is held. Acking first would
// let Do return at once (its done channel is buffered), and the test fails.
func TestPublishBeforeAck(t *testing.T) {
	pub := &heldPub{entered: make(chan struct{}), release: make(chan struct{})}
	tn := Open("w", NewState(NewSnapshot()), &memPersist{}, Options{Publisher: pub})
	t.Cleanup(tn.Close)
	t.Cleanup(pub.free) // runs first: a failed test must not leave the writer held
	addProject(t, tn, "T")
	pub.armed.Store(true)
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, err = tn.Do(context.Background(), alice, "", func(tx *Tx) (any, error) { return tx.Create(&CreateInput{Title: "x"}) })
	}()
	select {
	case <-pub.entered:
	case <-done:
		t.Fatal("Do returned before Publish was called")
	case <-time.After(5 * time.Second):
		t.Fatal("Publish was never called")
	}
	select {
	case <-done:
		t.Fatal("Do returned while Publish was held: the write was acked before it was published")
	case <-time.After(200 * time.Millisecond):
	}
	pub.free()
	<-done
	if err != nil {
		t.Fatal(err)
	}
}

// TestInvariantsRandomized drives random operations and, after each one,
// checks every incrementally maintained index against a full rebuild.
func TestInvariantsRandomized(t *testing.T) {
	seeds := 20
	steps := 400
	if testing.Short() {
		seeds, steps = 3, 200
	}
	for seed := int64(1); seed <= int64(seeds); seed++ {
		rng := rand.New(rand.NewSource(seed))
		st := projectState("T", "U")
		now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		statuses := []string{"backlog", "todo", "in_progress", "in_review", "done", "cancelled"}
		labels := []string{"area:a", "area:b", "type:bug", "x"}
		agents := []model.Actor{alice, bob, admin}
		pick := func() string {
			k := uint32(rng.Intn(int(st.nextN())) + 1)
			if id := st.id(k); id != "" {
				return id
			}
			return fmt.Sprintf("T-%d", 100000+k) // never issued
		}
		res := func(id string) uint32 { v, _ := st.Resolve(id); return v }
		projects := []string{"T", "U"}
		for i := 0; i < steps; i++ {
			now = now.Add(time.Duration(rng.Intn(90)) * time.Second)
			tx := newTx(st, agents[rng.Intn(len(agents))], now)
			var err error
			switch op := rng.Intn(12); {
			case op < 3:
				in := CreateInput{Title: "t", Project: projects[rng.Intn(2)], Labels: []string{labels[rng.Intn(len(labels))]}}
				for k := rng.Intn(3); k > 0 && st.nextN() > 1; k-- {
					in.DependsOn = append(in.DependsOn, pick())
				}
				if rng.Intn(3) == 0 && st.nextN() > 1 {
					in.Parent = pick()
				}
				_, err = tx.Create(&in)
			case op < 5:
				s := statuses[rng.Intn(len(statuses))]
				_, err = tx.Update(res(pick()), &UpdateInput{Status: &s})
			case op < 6:
				_, err = tx.Update(res(pick()), &UpdateInput{AddDeps: []string{pick()}, RemoveLabels: []string{"x"}})
			case op < 7:
				_, err = tx.Claim(&ClaimInput{Status: statuses[rng.Intn(4)], TTL: time.Duration(rng.Intn(120)+5) * time.Second})
			case op < 8:
				_, err = tx.Complete(res(pick()), nil)
			case op < 9:
				var ops []BatchOp
				_ = json.Unmarshal([]byte(fmt.Sprintf(`[{"op":"create","ref":"$a","title":"b","project":"U"},
					{"op":"update","id":"%s","add_depends_on":["$a"]},
					{"op":"update","id":"$a","add_depends_on":["%s"]}]`, pick(), pick())), &ops)
				_, err = tx.Batch(ops)
			case op < 10:
				id := res(pick())
				var v *uint64
				if tk := st.ticket(id); tk != nil {
					x := tk.Version
					v = &x
				}
				_, err = tx.Delete(id, v)
			case op < 11:
				var r *CommentResult
				if r, err = tx.Comment(res(pick()), "c", ""); err == nil && rng.Intn(2) == 0 {
					_, err = tx.DeleteComment(res(r.ID), r.Comment)
				}
			default:
				tx.ExpireLeases()
			}
			if err != nil {
				before := len(st.labelNames)
				tx.rollback()
				_ = before
			}
			checkInvariants(t, st, seed, i)
		}
	}
}

func checkInvariants(t *testing.T, st *State, seed int64, step int) {
	t.Helper()
	fresh := NewState(st.Snapshot())
	fail := func(what string) { t.Fatalf("seed %d step %d: %s diverged from rebuild", seed, step, what) }
	if st.nextTicket != fresh.nextTicket {
		fail("nextTicket")
	}
	if !st.depsOpen.Equals(fresh.depsOpen) {
		fail("depsOpen")
	}
	if !st.kidsOpen.Equals(fresh.kidsOpen) {
		fail("kidsOpen")
	}
	if !st.leased.Equals(fresh.leased) {
		fail("leased")
	}
	if !st.all.Equals(fresh.all) {
		fail("all")
	}
	for id, b := range fresh.byProject {
		if !b.Equals(st.byProject[id]) {
			fail("byProject")
		}
	}
	for id := range fresh.nums {
		a, b := slices.Clone(st.nums[id]), slices.Clone(fresh.nums[id])
		for len(a) > 0 && a[len(a)-1] == 0 {
			a = a[:len(a)-1]
		}
		for len(b) > 0 && b[len(b)-1] == 0 {
			b = b[:len(b)-1]
		}
		if !slices.Equal(a, b) {
			fail(fmt.Sprintf("nums[%d]", id))
		}
	}
	for i := range st.byCat {
		if !st.byCat[i].Equals(fresh.byCat[i]) {
			fail("byCat")
		}
	}
	for i := range st.byPrio {
		if !st.byPrio[i].Equals(fresh.byPrio[i]) {
			fail("byPrio")
		}
	}
	for id, b := range fresh.byStatus {
		if !b.Equals(st.byStatus[id]) {
			fail("byStatus")
		}
	}
	for id, b := range fresh.byLabel {
		if !b.Equals(st.byLabel[id]) {
			fail("byLabel")
		}
	}
	for i := range fresh.openDeps {
		if fresh.openDeps[i] != st.openDeps[i] {
			fail(fmt.Sprintf("openDeps[%d]", i))
		}
		if fresh.openKids[i] != st.openKids[i] {
			fail(fmt.Sprintf("openKids[%d]", i))
		}
		if len(fresh.unblocks[i])+len(st.unblocks[i]) > 0 && !reflect.DeepEqual(fresh.unblocks[i], st.unblocks[i]) {
			fail(fmt.Sprintf("unblocks[%d]", i))
		}
		if len(fresh.children[i])+len(st.children[i]) > 0 && !reflect.DeepEqual(fresh.children[i], st.children[i]) {
			fail(fmt.Sprintf("children[%d]", i))
		}
	}
	// Acyclic: every ticket can be topologically ordered.
	for _, tk := range st.tickets {
		if tk == nil {
			continue
		}
		for _, d := range tk.DependsOn {
			if st.pathTo(d, tk.N) != nil {
				t.Fatalf("seed %d step %d: cycle through %d", seed, step, tk.N)
			}
		}
	}
}

func claimIDs(t *testing.T, tn *Tenant, a model.Actor, ids ...string) *ClaimIDsResult {
	t.Helper()
	return must(do(t, tn, a, func(tx *Tx) (*ClaimIDsResult, error) { return tx.ClaimIDs(&ClaimIDsInput{IDs: ids}) }))
}

// leasesAcquired counts lease.acquired events committed so far.
func leasesAcquired(p *memPersist) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	k := 0
	for _, b := range p.batches {
		for _, e := range b.Events {
			if e.Type == model.EvLeaseAcquired {
				k++
			}
		}
	}
	return k
}

func TestClaimIDs(t *testing.T) {
	tn, p, c := newTenant(t)
	p0, p2 := 0, 2
	urgent := create(t, tn, CreateInput{Title: "urgent, not picked", Priority: &p0})
	low := create(t, tn, CreateInput{Title: "low", Priority: &p2, Body: "spec"})
	parked := create(t, tn, CreateInput{Title: "parked", Status: "backlog"})
	review := create(t, tn, CreateInput{Title: "review me", Status: "in_review"})
	exp := c.now().Add(DefaultLeaseTTL).UTC().Format(time.RFC3339)

	// Every named ticket is leased, in the order named, wherever it sits; a
	// repeated (or lowercase) id is one lease.
	r := claimIDs(t, tn, alice, review, low, parked, "t-"+low[2:])
	if r.Why != nil || len(r.Tickets) != 3 {
		t.Fatalf("claim = %+v", r)
	}
	for i, want := range []struct{ id, status string }{{review, "in_review"}, {low, "todo"}, {parked, "backlog"}} {
		v := r.Tickets[i]
		if v.ID != want.id || v.Status != want.status || v.Lease == nil || v.Lease.Holder != "alice" || v.Lease.Status != want.status {
			t.Fatalf("ticket %d = %+v (lease %+v), want %s claimed in place in %s", i, v, v.Lease, want.id, want.status)
		}
	}
	if r.Tickets[1].Body != "spec" {
		t.Fatalf("claim view has no body: %+v", r.Tickets[1])
	}
	if k := leasesAcquired(p); k != 3 {
		t.Fatalf("%d lease.acquired events, want 3", k)
	}

	// One ticket that can't be claimed means none is; why names only it.
	dep := create(t, tn, CreateInput{Title: "dep"})
	blocked := create(t, tn, CreateInput{Title: "blocked", DependsOn: []string{dep}})
	r = claimIDs(t, tn, bob, urgent, blocked)
	if r.Tickets != nil || !reflect.DeepEqual(r.Why, map[string]string{blocked: "blocked by " + dep}) {
		t.Fatalf("blocked = %+v", r)
	}
	// Leased by another agent: none leased, urgent included.
	r = claimIDs(t, tn, bob, urgent, low)
	if r.Tickets != nil || !reflect.DeepEqual(r.Why, map[string]string{low: "leased by alice until " + exp}) {
		t.Fatalf("held = %+v", r)
	}
	if k := leasesAcquired(p); k != 3 {
		t.Fatalf("a refused claim leased something: %d lease.acquired events", k)
	}
	_ = tn.Read(func(s *State) error {
		if s.leases[n(urgent)] != nil {
			t.Fatalf("%s leased by a refused claim", urgent)
		}
		return nil
	})

	// Every other reason, reported together; my own lease is refused too
	// (heartbeat renews it).
	epic := create(t, tn, CreateInput{Title: "epic"})
	create(t, tn, CreateInput{Title: "child", Parent: epic})
	finished := create(t, tn, CreateInput{Title: "finished", Status: "done"})
	gone := create(t, tn, CreateInput{Title: "dropped", Status: "cancelled"})
	r = claimIDs(t, tn, alice, "T-999", epic, finished, gone, review, urgent)
	want := map[string]string{
		"T-999":  "not found",
		epic:     "has open children",
		finished: "status done (finished)",
		gone:     "status cancelled (finished)",
		review:   "leased by alice until " + exp,
	}
	if r.Tickets != nil || !reflect.DeepEqual(r.Why, want) {
		t.Fatalf("why = %v\nwant %v", r.Why, want)
	}

	// claim_next is unaffected: it takes the next ticket from the ready queue.
	if got := claim(t, tn, bob, ClaimInput{}); got == nil || got.ID != urgent {
		t.Fatalf("claim_next = %+v, want %s", got, urgent)
	}

	// Bad input.
	for name, in := range map[string][]string{"empty": nil, "malformed": {"nope"}} {
		if _, err := do(t, tn, alice, func(tx *Tx) (*ClaimIDsResult, error) { return tx.ClaimIDs(&ClaimIDsInput{IDs: in}) }); code(err) != model.CodeInvalid {
			t.Fatalf("%s ids: %v", name, err)
		}
	}
	many := make([]string, MaxClaimIDs+1)
	for i := range many {
		many[i] = fmt.Sprint(i + 1)
	}
	if _, err := do(t, tn, alice, func(tx *Tx) (*ClaimIDsResult, error) { return tx.ClaimIDs(&ClaimIDsInput{IDs: many}) }); code(err) != model.CodeInvalid {
		t.Fatalf("too many ids: %v", err)
	}
}
