package hooks

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/engine"
	"github.com/brendanstennett/quick-ticket/internal/model"
	"github.com/brendanstennett/quick-ticket/internal/tenant"
)

var root = model.Actor{Workspace: "ws", Name: "root", Scope: model.ScopeAdmin}

// receiver is a test webhook endpoint. It checks every signature and
// records the deliveries it acknowledged; status picks its answer.
type receiver struct {
	t      *testing.T
	srv    *httptest.Server
	secret atomic.Pointer[string]
	status atomic.Int32 // 0 = 200
	hang   atomic.Bool

	mu       sync.Mutex
	got      []Delivery // acknowledged (2xx)
	attempts int
}

func newReceiver(t *testing.T) *receiver {
	rc := &receiver{t: t}
	rc.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body) // the server notices a hang-up only once the body is read
		if rc.hang.Load() {
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
			}
			return
		}
		ts := r.Header.Get(HeaderTimestamp)
		if sec := rc.secret.Load(); sec != nil && r.Header.Get(HeaderSignature) != Sign(*sec, ts, body) {
			t.Errorf("bad signature %q", r.Header.Get(HeaderSignature))
		}
		if r.Header.Get(HeaderHook) == "" || ts == "" {
			t.Errorf("missing hook/timestamp headers: %v", r.Header)
		}
		var d Delivery
		if err := json.Unmarshal(body, &d); err != nil {
			t.Errorf("body: %v: %s", err, body)
		}
		rc.mu.Lock()
		rc.attempts++
		code := int(rc.status.Load())
		if code == 0 {
			code = 200
		}
		if code < 300 {
			rc.got = append(rc.got, d)
		}
		rc.mu.Unlock()
		w.WriteHeader(code)
	}))
	t.Cleanup(rc.srv.Close)
	return rc
}

// seqs is every acknowledged event's seq, in delivery order.
func (rc *receiver) seqs() []uint64 {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	var out []uint64
	for _, d := range rc.got {
		for _, e := range d.Events {
			out = append(out, e.Seq)
		}
	}
	return out
}

func (rc *receiver) deliveries() []Delivery {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return append([]Delivery(nil), rc.got...)
}

func fastOpts() Options {
	return Options{AllowPrivate: true, BackoffMin: 5 * time.Millisecond, BackoffMax: 20 * time.Millisecond,
		FailAfter: 200 * time.Millisecond, FailAttempts: 3, Flush: 20 * time.Millisecond, Timeout: 2 * time.Second}
}

type env struct {
	t    *testing.T
	dir  string
	m    *Manager
	reg  *tenant.Registry
	h    *tenant.Handle
	once sync.Once
}

// open starts a manager and registry over dir (a restart when dir is
// reused) and opens workspace "ws".
func open(t *testing.T, dir string, o Options) *env {
	t.Helper()
	m := New(o)
	reg, err := tenant.NewRegistry(dir, tenant.Options{OnLoad: m.Opened})
	if err != nil {
		t.Fatal(err)
	}
	m.Bind(reg)
	h, err := reg.Get(context.Background(), "ws")
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, m: m, reg: reg, h: h}
	t.Cleanup(e.close)
	return e
}

// close shuts down cleanly: the manager flushes cursors first.
func (e *env) close() {
	e.once.Do(func() {
		e.m.Close()
		e.reg.Close()
	})
}

// crash shuts down without the manager's flush: the registry goes first,
// so deliverers find the workspace closed.
func (e *env) crash() {
	e.once.Do(func() {
		e.reg.Close()
		e.m.Close()
	})
}

func (e *env) do(fn func(tx *engine.Tx) (any, error)) {
	e.t.Helper()
	if _, err := e.h.Tenant.Do(context.Background(), root, "", fn); err != nil {
		e.t.Fatal(err)
	}
	e.published()
}

// published waits for the hub to publish every committed event: the
// tenant acks a write before publishing it, so Hub.Last() read straight
// after a write could miss it.
func (e *env) published() {
	e.t.Helper()
	seq := e.h.Tenant.CommittedSeq()
	if seq == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := e.h.Hub.Wait(ctx, seq-1); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) project() {
	e.do(func(tx *engine.Tx) (any, error) {
		return tx.CreateProject(&engine.ProjectInput{Prefix: "T", Name: "T"})
	})
}

// tickets creates n tickets in one command (one commit, one publish).
func (e *env) tickets(n int) {
	e.do(func(tx *engine.Tx) (any, error) {
		for range n {
			if _, err := tx.Create(&engine.CreateInput{Title: "x"}); err != nil {
				return nil, err
			}
		}
		return nil, nil
	})
}

// hook registers a hook from the log head, through Reconfigure as the API
// does.
func (e *env) hook(rc *receiver, f engine.HookFilter) string {
	e.t.Helper()
	id, secret := NewID(), NewSecret()
	rc.secret.Store(&secret)
	head := e.h.Hub.Last()
	var ts time.Time
	if ev, ok, _ := e.h.Hub.EventAt(context.Background(), head); ok {
		ts = ev.TS
	}
	err := e.m.Reconfigure(e.h, id, false, func() error {
		_, err := e.h.Tenant.Do(context.Background(), root, "", func(tx *engine.Tx) (any, error) {
			return tx.CreateHook(id, rc.srv.URL+"/in", secret, f, head, ts)
		})
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	e.published()
	return id
}

func (e *env) status(id string) engine.HookStatus {
	var st engine.HookStatus
	e.h.Tenant.Read(func(s *engine.State) error { _, _, st, _ = s.Hook(id); return nil })
	return st
}

func (e *env) setEnabled(id string, on, rebaseline bool) {
	e.t.Helper()
	if err := e.m.Reconfigure(e.h, id, rebaseline, func() error {
		_, err := e.h.Tenant.Do(context.Background(), root, "", func(tx *engine.Tx) (any, error) {
			return tx.UpdateHook(id, engine.HookUpdate{Enabled: &on})
		})
		return err
	}); err != nil {
		e.t.Fatal(err)
	}
	e.published()
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// contiguous reports whether seqs is from+1, from+2, ... to.
func contiguous(seqs []uint64, from, to uint64) bool {
	if uint64(len(seqs)) != to-from {
		return false
	}
	for i, s := range seqs {
		if s != from+uint64(i)+1 {
			return false
		}
	}
	return true
}

// Matching events arrive batched, signed, in order and exactly once; the
// cursor is persisted (debounced) and the sidecar records it.
func TestDeliversBatchedSignedInOrder(t *testing.T) {
	rc := newReceiver(t)
	e := open(t, t.TempDir(), fastOpts())
	e.project()
	start := e.h.Hub.Last()
	id := e.hook(rc, engine.HookFilter{})
	created := e.h.Hub.Last() // the hook.created event is delivered too
	e.tickets(5)
	for range 3 {
		e.tickets(1)
	}
	head := e.h.Hub.Last()
	waitFor(t, "every event", func() bool { return len(rc.seqs()) == int(head-start) })
	if s := rc.seqs(); !contiguous(s, start, head) {
		t.Fatalf("delivered seqs %v, want %d..%d in order", s, start+1, head)
	}
	ds := rc.deliveries()
	found := false
	for _, d := range ds {
		if len(d.Events) >= 5 {
			found = true // later commits may join the same read
		}
		if last := d.Events[len(d.Events)-1].Seq; d.Cursor != last {
			t.Errorf("delivery cursor %d, last event %d", d.Cursor, last)
		}
	}
	if !found {
		t.Errorf("the 5-ticket commit was not one request: %d deliveries", len(ds))
	}
	if ds[0].Events[0].Seq != created || ds[0].Events[0].Type != model.EvHookCreated {
		t.Errorf("first event = %+v, want the hook's own hook.created", ds[0].Events[0])
	}
	waitFor(t, "cursor persisted", func() bool { return e.status(id).Cursor == head })
	waitFor(t, "sidecar", func() bool {
		mk, ok, _ := e.m.files.get(e.m.sidecar("ws"), id)
		return ok && mk.Seq == head
	})
	if p := Pending(filepath.Join(e.dir, "tenants")); len(p) != 1 || p[0] != "ws" {
		t.Errorf("Pending = %v", p)
	}
}

// Events the filter drops still move the cursor; only matches are sent.
func TestFilterAdvancesCursorPastUnmatched(t *testing.T) {
	rc := newReceiver(t)
	e := open(t, t.TempDir(), fastOpts())
	e.project()
	id := e.hook(rc, engine.HookFilter{Types: []string{"comment"}})
	e.tickets(3)
	head := e.h.Hub.Last()
	waitFor(t, "cursor past unmatched events", func() bool { return e.status(id).Cursor == head })
	if n := len(rc.deliveries()); n != 0 {
		t.Fatalf("%d deliveries for unmatched events", n)
	}
	e.do(func(tx *engine.Tx) (any, error) { return tx.Comment(1, "hi") })
	waitFor(t, "the comment", func() bool { return len(rc.seqs()) == 1 })
	if d := rc.deliveries()[0]; d.Events[0].Type != model.EvCommentAdded || d.Events[0].ID != "T-1" {
		t.Fatalf("delivered %+v", d.Events)
	}
}

// A receiver that fails is retried from the same cursor, which is not
// persisted past what was acknowledged; a sustained failure marks the hook
// failing; re-enabling delivers the backlog with nothing lost.
func TestRetryFailingAndReenable(t *testing.T) {
	rc := newReceiver(t)
	rc.status.Store(500)
	e := open(t, t.TempDir(), fastOpts())
	e.project()
	start := e.h.Hub.Last()
	id := e.hook(rc, engine.HookFilter{})
	e.tickets(2)
	waitFor(t, "failing", func() bool { return e.status(id).Failing() })
	st := e.status(id)
	if st.Cursor != start || !strings.Contains(st.LastError, "HTTP 500") {
		t.Fatalf("failing status = %+v, want cursor %d and the HTTP error", st, start)
	}
	rc.mu.Lock()
	attempts := rc.attempts
	rc.mu.Unlock()
	if attempts < 3 {
		t.Fatalf("%d attempts before failing", attempts)
	}
	waitFor(t, "the failing hook's deliverer to stop", func() bool { _, running := e.m.Live("ws", id); return !running })
	e.tickets(2) // backlog while paused
	rc.status.Store(200)
	e.setEnabled(id, true, true)
	head := e.h.Hub.Last()
	waitFor(t, "the backlog", func() bool { return len(rc.seqs()) == int(head-start) })
	if s := rc.seqs(); !contiguous(s, start, head) {
		t.Fatalf("after re-enable: %v, want %d..%d", s, start+1, head)
	}
	if st := e.status(id); st.Failing() || st.LastError != "" {
		t.Fatalf("still failing: %+v", st)
	}
}

// A crash re-sends only what was delivered but not yet persisted; a clean
// shutdown flushes, so a restart re-sends nothing.
func TestRestartResendsOnlyUnflushed(t *testing.T) {
	rc := newReceiver(t)
	dir := t.TempDir()
	o := fastOpts()
	o.Flush = time.Hour // nothing is persisted while running
	e := open(t, dir, o)
	e.project()
	start := e.h.Hub.Last()
	e.hook(rc, engine.HookFilter{})
	e.tickets(3)
	head := e.h.Hub.Last()
	waitFor(t, "first delivery", func() bool { return len(rc.seqs()) == int(head-start) })
	e.crash()

	first := rc.seqs()
	rc.mu.Lock()
	rc.got = nil
	rc.mu.Unlock()
	o.Flush = 20 * time.Millisecond
	e = open(t, dir, o)
	waitFor(t, "re-send", func() bool { return len(rc.seqs()) == len(first) })
	if s := rc.seqs(); !contiguous(s, start, head) {
		t.Fatalf("re-sent %v, want exactly the unflushed %v", s, first)
	}
	e.close()

	rc.mu.Lock()
	rc.got = nil
	rc.mu.Unlock()
	e = open(t, dir, o)
	time.Sleep(100 * time.Millisecond)
	if s := rc.seqs(); len(s) != 0 {
		t.Fatalf("a clean restart re-sent %v", s)
	}
}

// Restoring an older copy of the workspace rewinds the cursor with the
// log; the sidecar's high-water mark catches it and the hook fails with
// cursor_reset instead of sending reused seqs. A reset resumes at head.
func TestRestoreMarksCursorReset(t *testing.T) {
	rc := newReceiver(t)
	dir := t.TempDir()
	e := open(t, dir, fastOpts())
	e.project()
	id := e.hook(rc, engine.HookFilter{})
	e.tickets(1)
	waitFor(t, "cursor at head", func() bool { return e.status(id).Cursor == e.h.Hub.Last() })
	e.close()
	db := filepath.Join(dir, "tenants", "ws.db")
	backup, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}

	e = open(t, dir, fastOpts())
	e.tickets(3)
	waitFor(t, "cursor at head", func() bool { return e.status(id).Cursor == e.h.Hub.Last() })
	e.close()

	// Restore the .db from the backup, keep the sidecar.
	for _, f := range []string{db + "-wal", db + "-shm"} {
		os.Remove(f)
	}
	if err := os.WriteFile(db, backup, 0o600); err != nil {
		t.Fatal(err)
	}
	before := len(rc.seqs())
	e = open(t, dir, fastOpts())
	waitFor(t, "cursor_reset", func() bool { return e.status(id).Failing() })
	if st := e.status(id); !strings.HasPrefix(st.LastError, "cursor_reset:") {
		t.Fatalf("status = %+v", st)
	}
	e.tickets(2) // reuses seqs the receiver has seen
	time.Sleep(50 * time.Millisecond)
	if n := len(rc.seqs()); n != before {
		t.Fatalf("delivered %d events after a restore", n-before)
	}

	head := e.h.Hub.Last()
	ev, _, _ := e.h.Hub.EventAt(context.Background(), head)
	if err := e.m.Reconfigure(e.h, id, true, func() error {
		_, err := e.h.Tenant.Do(context.Background(), root, "", func(tx *engine.Tx) (any, error) {
			return nil, tx.SetHookStatus(id, engine.HookStatus{Cursor: head, CursorTS: ev.TS})
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	e.tickets(1)
	waitFor(t, "delivery after reset", func() bool { return len(rc.seqs()) == before+1 })
	if s := rc.seqs(); s[len(s)-1] != head+1 {
		t.Fatalf("after reset delivered %v", s[before:])
	}
}

// A receiver that hangs costs the API nothing: writes commit at once.
func TestHangingReceiverDoesNotBlockWrites(t *testing.T) {
	rc := newReceiver(t)
	rc.hang.Store(true)
	e := open(t, t.TempDir(), fastOpts())
	e.project()
	e.hook(rc, engine.HookFilter{})
	for range 20 {
		start := time.Now()
		e.tickets(1)
		if d := time.Since(start); d > 500*time.Millisecond {
			t.Fatalf("a write took %v behind a hanging receiver", d)
		}
	}
}

// Without the operator flag, private addresses are refused when created
// and when dialed (the receiver here is on loopback).
func TestRefusesPrivateAddresses(t *testing.T) {
	ctx := context.Background()
	for _, u := range []string{"http://127.0.0.1:9/x", "http://localhost/x", "http://10.0.0.5/", "http://[::1]/", "http://169.254.169.254/latest", "http://100.100.1.1/"} {
		if err := CheckURL(ctx, u, false); err == nil {
			t.Errorf("CheckURL(%s) allowed a private address", u)
		}
		if err := CheckURL(ctx, u, true); err != nil {
			t.Errorf("CheckURL(%s) with allowPrivate: %v", u, err)
		}
	}
	for _, u := range []string{"ftp://example.com", "/relative", "https://"} {
		if err := CheckURL(ctx, u, true); err == nil {
			t.Errorf("CheckURL(%s) accepted", u)
		}
	}
	if err := CheckURL(ctx, "https://8.8.8.8/hook", false); err != nil {
		t.Errorf("public address refused: %v", err)
	}

	rc := newReceiver(t)
	o := fastOpts()
	o.AllowPrivate = false
	e := open(t, t.TempDir(), o)
	e.project()
	id := e.hook(rc, engine.HookFilter{})
	e.tickets(1)
	waitFor(t, "failing", func() bool { return e.status(id).Failing() })
	if st := e.status(id); !strings.Contains(st.LastError, "refusing to connect") {
		t.Fatalf("last error = %q", st.LastError)
	}
	if n := len(rc.deliveries()); n != 0 {
		t.Fatalf("%d deliveries reached a loopback receiver", n)
	}
}
