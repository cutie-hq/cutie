// Package hooks delivers a workspace's events to its outbound webhooks
// (T-101). A hook is a watcher with a durable cursor: its deliverer reads
// the event log from the cursor (watch.Hub), POSTs the events its filter
// matches in one signed request, and advances the cursor past everything
// it read once the receiver answers 2xx. Nothing is added to the commit
// path but the cursor itself, a debounced non-event write through the
// Tenant. The server emits facts; any automation lives in the receiver.
package hooks

import (
	"bytes"
	"context"
	"crypto/hmac"
	crand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/engine"
	"github.com/brendanstennett/quick-ticket/internal/model"
	"github.com/brendanstennett/quick-ticket/internal/tenant"
	"github.com/brendanstennett/quick-ticket/internal/watch"
)

// Headers on every delivery.
const (
	HeaderSignature = "X-QT-Signature"
	HeaderTimestamp = "X-QT-Timestamp"
	HeaderHook      = "X-QT-Hook"
)

// Delivery is the body of one POST: the matching events, in order, and
// the cursor after this batch (the last seq read, matched or not).
type Delivery struct {
	Events []model.Event `json:"events"`
	Cursor uint64        `json:"cursor"`
}

// Sign is the X-QT-Signature value for a delivery: HMAC-SHA256 over the
// timestamp header, a dot, and the body, so a receiver can trust the
// timestamp it uses to reject replays.
func Sign(secret, ts string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(ts))
	m.Write([]byte{'.'})
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

// NewID returns a fresh hook id.
func NewID() string { return "h_" + randHex(8) }

// NewSecret returns a fresh signing secret.
func NewSecret() string { return "qtwh_" + randHex(24) }

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := crand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// Options tune delivery; zero values take the defaults.
type Options struct {
	// AllowPrivate lets hooks reach loopback, private and link-local
	// addresses (qt serve --hooks-allow-private; on for local boards).
	AllowPrivate bool
	Timeout      time.Duration // per request; default 10 s
	BackoffMin   time.Duration // default 1 s
	BackoffMax   time.Duration // default 2 min
	// A hook is marked failing, and delivery pauses, once it has failed
	// continuously for FailAfter over at least FailAttempts attempts.
	FailAfter    time.Duration // default 15 min
	FailAttempts int           // default 3
	Flush        time.Duration // cursor write debounce; default 1 s
	Batch        int           // events read per request; default 100
	Version      string
	Logger       *slog.Logger
	// Transport replaces the SSRF-checking transport (tests only).
	Transport http.RoundTripper
}

func (o *Options) defaults() {
	set := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	set(&o.Timeout, 10*time.Second)
	set(&o.BackoffMin, time.Second)
	set(&o.BackoffMax, 2*time.Minute)
	set(&o.FailAfter, 15*time.Minute)
	set(&o.Flush, time.Second)
	if o.FailAttempts <= 0 {
		o.FailAttempts = 3
	}
	if o.Batch <= 0 {
		o.Batch = 100
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
}

type key struct{ ws, id string }

// Manager runs one deliverer per enabled hook of every open workspace.
type Manager struct {
	o      Options
	reg    *tenant.Registry
	client *http.Client
	files  hwmFiles

	mu     sync.Mutex
	ds     map[key]*deliverer
	cfg    map[key]*sync.Mutex
	closed bool
	base   context.Context
	cancel context.CancelFunc
}

// New builds a manager; Bind gives it the registry before any workspace
// opens.
func New(o Options) *Manager {
	o.defaults()
	m := &Manager{o: o, ds: map[key]*deliverer{}, cfg: map[key]*sync.Mutex{}}
	m.base, m.cancel = context.WithCancel(context.Background())
	tr := o.Transport
	if tr == nil {
		d := &net.Dialer{Timeout: o.Timeout, KeepAlive: 30 * time.Second}
		if !o.AllowPrivate {
			d.Control = dialControl
		}
		// No proxy: a proxy would dial on our behalf and bypass the
		// address check.
		tr = &http.Transport{Proxy: nil, DialContext: d.DialContext, ForceAttemptHTTP2: true,
			MaxIdleConnsPerHost: 2, IdleConnTimeout: 90 * time.Second, TLSHandshakeTimeout: o.Timeout}
	}
	m.client = &http.Client{Transport: tr, Timeout: o.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return m
}

// Bind sets the registry (the manager is built first so the registry's
// OnLoad can call Opened).
func (m *Manager) Bind(reg *tenant.Registry) { m.reg = reg }

// AllowPrivate reports whether hooks may reach private addresses.
func (m *Manager) AllowPrivate() bool { return m.o.AllowPrivate }

func (m *Manager) sidecar(ws string) string { return m.reg.Path(ws) + SidecarSuffix }

// Start opens each workspace in ids (those with a sidecar: see Pending)
// so hooks with a backlog deliver it; they idle-evict as usual afterwards.
// Opening runs the registry's OnLoad, which starts the deliverers.
func (m *Manager) Start(ids []string) {
	for _, ws := range ids {
		go func() {
			ctx, cancel := context.WithTimeout(m.base, time.Minute)
			defer cancel()
			if _, err := m.reg.Get(ctx, ws); err != nil && m.base.Err() == nil {
				m.o.Logger.Warn("hooks: workspace did not open", "workspace", ws, "err", err)
			}
		}()
	}
}

type hookRow struct {
	hook engine.Hook
	sec  engine.HookSecret
	st   engine.HookStatus
}

func (m *Manager) rows(h *tenant.Handle, only string) []hookRow {
	var out []hookRow
	h.Tenant.Read(func(s *engine.State) error {
		for _, hk := range s.Hooks() {
			if only != "" && hk.ID != only {
				continue
			}
			_, sec, st, _ := s.Hook(hk.ID)
			out = append(out, hookRow{hk, sec, st})
		}
		return nil
	})
	return out
}

// Opened starts the deliverers of workspace h, replacing any left from an
// earlier handle (a reload). The registry calls it from OnLoad; it never
// blocks on delivery.
func (m *Manager) Opened(_ context.Context, h *tenant.Handle) error {
	m.mu.Lock()
	var stale []*deliverer
	for k, d := range m.ds {
		if k.ws == h.ID && d.h != h {
			stale = append(stale, d)
			delete(m.ds, k)
		}
	}
	m.mu.Unlock()
	for _, d := range stale {
		d.stop()
	}
	for _, r := range m.rows(h, "") {
		m.startIf(h, r)
	}
	return nil
}

func (m *Manager) startIf(h *tenant.Handle, r hookRow) {
	if !r.hook.Enabled || r.st.Failing() {
		return
	}
	k := key{h.ID, r.hook.ID}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.ds[k] != nil {
		return
	}
	ctx, cancel := context.WithCancel(m.base)
	d := &deliverer{m: m, h: h, k: k, url: r.sec.URL, secret: r.sec.Secret, filter: Filter(r.hook.Filter),
		cursor: r.st.Cursor, ts: r.st.CursorTS, saved: r.st.Cursor, cancel: cancel, done: make(chan struct{})}
	m.ds[k] = d
	go d.run(ctx)
}

func (m *Manager) take(k key) *deliverer {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.ds[k]
	delete(m.ds, k)
	return d
}

func (m *Manager) cfgLock(k key) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.cfg[k]
	if l == nil {
		l = &sync.Mutex{}
		m.cfg[k] = l
	}
	return l
}

// Reconfigure runs write (an admin change to hook id) with the hook's
// deliverer stopped, so its last cursor flush lands before the change and
// never after it, then starts it again from the new configuration. With
// rebaseline, the restore high-water mark is reset to the hook's cursor
// (after a reset, or re-enabling a hook that failed). A hook that no
// longer exists has its mark removed.
func (m *Manager) Reconfigure(h *tenant.Handle, id string, rebaseline bool, write func() error) error {
	k := key{h.ID, id}
	l := m.cfgLock(k)
	l.Lock()
	defer l.Unlock()
	if d := m.take(k); d != nil {
		d.stop()
	}
	err := write()
	rs := m.rows(h, id)
	if len(rs) == 0 {
		if ferr := m.files.set(m.sidecar(h.ID), id, nil); ferr != nil {
			m.o.Logger.Warn("hooks: sidecar", "workspace", h.ID, "err", ferr)
		}
		return err
	}
	if rebaseline && err == nil {
		mk := &mark{Seq: rs[0].st.Cursor, TS: rs[0].st.CursorTS}
		if ferr := m.files.set(m.sidecar(h.ID), id, mk); ferr != nil {
			m.o.Logger.Warn("hooks: sidecar", "workspace", h.ID, "err", ferr)
		}
	}
	m.startIf(h, rs[0])
	return err
}

// Live is a running deliverer's view, fresher than the persisted status.
type Live struct {
	Cursor        uint64
	LastError     string
	RetryingSince time.Time
}

// Live returns hook id's running deliverer state, if it is running.
func (m *Manager) Live(ws, id string) (Live, bool) {
	m.mu.Lock()
	d := m.ds[key{ws, id}]
	m.mu.Unlock()
	if d == nil {
		return Live{}, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.live, true
}

// Close stops every deliverer, flushing its cursor. In-flight requests are
// abandoned: their batch is not acknowledged, so it is sent again later.
// Call it before closing the registry.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	ds := m.ds
	m.ds = map[key]*deliverer{}
	m.mu.Unlock()
	m.cancel()
	for _, d := range ds {
		<-d.done
	}
}

// Filter is a hook filter as a watch filter.
func Filter(f engine.HookFilter) *watch.Filter {
	w := &watch.Filter{Project: f.Project}
	set := func(xs []string) map[string]bool {
		if len(xs) == 0 {
			return nil
		}
		m := make(map[string]bool, len(xs))
		for _, x := range xs {
			m[x] = true
		}
		return m
	}
	w.Types, w.IDs, w.NotActors = set(f.Types), set(f.IDs), set(f.ExcludeActors)
	return w
}

type deliverer struct {
	m      *Manager
	h      *tenant.Handle
	k      key
	url    string
	secret string
	filter *watch.Filter
	cancel context.CancelFunc
	done   chan struct{}

	// Writer goroutine only.
	cursor uint64    // delivered through (acknowledged)
	ts     time.Time // timestamp of the event at cursor
	saved  uint64    // persisted cursor

	mu   sync.Mutex
	live Live
}

func (d *deliverer) stop() {
	d.cancel()
	<-d.done
}

func (d *deliverer) log() *slog.Logger {
	return d.m.o.Logger.With("workspace", d.k.ws, "hook", d.k.id)
}

func (d *deliverer) setLive(errText string, since time.Time) {
	d.mu.Lock()
	d.live = Live{Cursor: d.cursor, LastError: errText, RetryingSince: since}
	d.mu.Unlock()
}

func (d *deliverer) run(ctx context.Context) {
	defer close(d.done)
	defer func() {
		d.m.mu.Lock()
		if d.m.ds[d.k] == d {
			delete(d.m.ds, d.k)
		}
		d.m.mu.Unlock()
	}()
	hub := d.h.Hub
	holding := false
	hold := func(on bool) {
		if on != holding {
			holding = on
			if on {
				hub.Watching(1)
			} else {
				hub.Watching(-1)
			}
		}
	}
	// Flush before letting go of the workspace, so eviction never drops
	// an unpersisted cursor.
	defer func() {
		d.flush()
		hold(false)
	}()
	d.setLive("", time.Time{})
	if reset, err := d.checkMark(ctx); err != nil {
		d.log().Warn("hooks: high-water mark unreadable; re-baselined", "err", err)
	} else if reset != "" {
		d.log().Error("hooks: history rewound under the hook; marked failing", "err", reset)
		d.fail(reset, time.Now(), false)
		return
	}
	o := d.m.o
	lastFlush := time.Now()
	for ctx.Err() == nil {
		evs, err := hub.Since(ctx, d.cursor, o.Batch)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			d.log().Warn("hooks: reading the log", "err", err)
			if !sleep(ctx, o.BackoffMin) {
				return
			}
			continue
		}
		if len(evs) == 0 {
			if d.cursor != d.saved {
				due := lastFlush.Add(o.Flush)
				if !time.Now().Before(due) {
					if !d.flush() {
						return
					}
					lastFlush = time.Now()
					continue
				}
				wctx, cancel := context.WithDeadline(ctx, due)
				err := hub.Wait(wctx, d.cursor)
				cancel()
				if errors.Is(err, watch.ErrClosed) || ctx.Err() != nil {
					return
				}
				continue
			}
			hold(false)
			if err := hub.Wait(ctx, d.cursor); err != nil {
				return // unloaded (the next open restarts us) or stopped
			}
			continue
		}
		hold(true)
		var matched []model.Event
		for i := range evs {
			if d.filter.Match(&evs[i]) {
				matched = append(matched, evs[i])
			}
		}
		last := evs[len(evs)-1]
		if len(matched) > 0 && !d.deliver(ctx, matched, last.Seq) {
			return
		}
		d.cursor, d.ts = last.Seq, last.TS
		d.setLive("", time.Time{})
		if time.Since(lastFlush) >= o.Flush {
			if !d.flush() {
				return
			}
			lastFlush = time.Now()
		}
	}
}

// checkMark compares the hook's high-water mark with the log. A mark the
// log no longer has (restored from a backup, or commits lost under
// --sync normal) returns a reset description. No mark yet records one.
func (d *deliverer) checkMark(ctx context.Context) (reset string, err error) {
	path := d.m.sidecar(d.k.ws)
	mk, ok, err := d.m.files.get(path, d.k.id)
	if err == nil && ok {
		cerr := watch.CheckCursor(ctx, d.h.Hub, mk.Seq, mk.TS)
		var me *model.Error
		if errors.As(cerr, &me) && me.Code == model.CodeCursorReset {
			return fmt.Sprintf("cursor_reset: delivered through seq %d, but the log (now ending at %d) no longer has that event; "+
				"reset the hook to skip to the head, or re-enable it to deliver from seq %d (the receiver must forget seqs above it)",
				mk.Seq, d.h.Hub.Last(), d.saved), nil
		}
		if cerr != nil {
			return "", cerr
		}
		return "", nil
	}
	if serr := d.m.files.set(path, d.k.id, &mark{Seq: d.saved, TS: d.ts}); serr != nil && err == nil {
		err = serr
	}
	return "", err
}

// flush persists the cursor (a non-event write through the Tenant), then
// the high-water mark. False when the workspace or hook is gone.
func (d *deliverer) flush() bool {
	if d.cursor == d.saved {
		return true
	}
	if !d.persist(engine.HookStatus{Cursor: d.cursor, CursorTS: d.ts}) {
		return false
	}
	d.saved = d.cursor
	if err := d.m.files.set(d.m.sidecar(d.k.ws), d.k.id, &mark{Seq: d.cursor, TS: d.ts}); err != nil {
		d.log().Warn("hooks: sidecar", "err", err)
	}
	return true
}

func (d *deliverer) persist(st engine.HookStatus) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := d.h.Tenant.Do(ctx, engine.SystemActor, "", func(tx *engine.Tx) (any, error) {
		return nil, tx.SetHookStatus(d.k.id, st)
	})
	if err != nil {
		if !engine.IsUnavailable(err) {
			d.log().Warn("hooks: saving the cursor", "err", err)
		}
		return false
	}
	return true
}

// fail marks the hook failing (delivery pauses until an admin re-enables
// or resets it), persisting the cursor delivered so far.
func (d *deliverer) fail(why string, since time.Time, updateMark bool) {
	if d.persist(engine.HookStatus{Cursor: d.cursor, CursorTS: d.ts, FailingSince: since.UTC(), LastError: why}) {
		d.saved = d.cursor
		if updateMark {
			if err := d.m.files.set(d.m.sidecar(d.k.ws), d.k.id, &mark{Seq: d.cursor, TS: d.ts}); err != nil {
				d.log().Warn("hooks: sidecar", "err", err)
			}
		}
	}
}

// deliver POSTs one batch until the receiver answers 2xx (true), the
// deliverer stops, or the hook fails (false).
func (d *deliverer) deliver(ctx context.Context, evs []model.Event, cursor uint64) bool {
	body, err := json.Marshal(Delivery{Events: evs, Cursor: cursor})
	if err != nil {
		panic(err)
	}
	o := d.m.o
	var first time.Time
	attempts := 0
	backoff := o.BackoffMin
	for {
		err := d.post(ctx, body)
		if err == nil {
			if attempts > 0 {
				d.log().Info("hooks: delivering again", "after_attempts", attempts)
			}
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		attempts++
		if first.IsZero() {
			first = time.Now()
		}
		d.setLive(err.Error(), first)
		d.log().Warn("hooks: delivery failed", "attempt", attempts, "err", err)
		if attempts >= o.FailAttempts && time.Since(first) >= o.FailAfter {
			d.log().Error("hooks: failing; delivery paused", "since", first, "err", err)
			d.fail(err.Error(), first, true)
			return false
		}
		// Full jitter over [backoff/2, backoff].
		wait := backoff/2 + time.Duration(rand.Int64N(int64(backoff/2)+1))
		if !sleep(ctx, wait) {
			return false
		}
		backoff = min(backoff*2, o.BackoffMax)
	}
}

func (d *deliverer) post(ctx context.Context, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "qt/"+d.m.o.Version)
	req.Header.Set(HeaderHook, d.k.id)
	req.Header.Set(HeaderTimestamp, ts)
	req.Header.Set(HeaderSignature, Sign(d.secret, ts, body))
	resp, err := d.m.client.Do(req)
	if err != nil {
		// url.Error repeats the URL, which can carry a credential.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return err
	}
	defer resp.Body.Close()
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	msg := fmt.Sprintf("HTTP %d", resp.StatusCode)
	if s := strings.TrimSpace(strings.ToValidUTF8(string(snippet), "")); s != "" {
		msg += ": " + s
	}
	return errors.New(msg)
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}
