//go:build !windows

// Command qtchaos breaks a real `qt serve` process while agents, an SSE watcher
// and a change-feed follower are using it, then checks that nothing was lost,
// duplicated or diverged.
//
// Faults injected while the workload runs:
//   - the server is SIGKILLed, SIGTERMed or SIGSTOPped/SIGCONTed at random
//   - every client connection goes through a proxy that delays traffic,
//     resets connections and truncates responses
//   - the follower is stopped at random and resumes from its cursor
//
// Afterwards, with faults off:
//   - every acknowledged write is present (creates, comments, versions)
//   - idempotent retries applied exactly once (unique titles/comments)
//   - the change feed is gap-free and replays to the server's state
//   - the SSE watcher saw every event exactly once, in order
//   - the follower matches the server field-for-field
//   - `qt admin verify` passes (projections == event replay)
//
// It isn't built on Windows, which has no SIGSTOP/SIGCONT (T-254).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"database/sql"

	_ "github.com/mattn/go-sqlite3"

	"github.com/cutie-hq/cutie/internal/client"
	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/model"
)

var (
	qtBin    = flag.String("qt", "bin/qt", "qt binary (runs `qt serve` and `qt admin`)")
	dir      = flag.String("dir", "", "work directory (default: a new temp dir)")
	duration = flag.Duration("duration", 60*time.Second, "how long to inject faults")
	writers  = flag.Int("writers", 8, "concurrent writer agents")
	syncMode = flag.String("sync", "full", "qt serve --sync mode")
	noKill   = flag.Bool("no-kill", false, "don't signal the server (network + follower faults only)")
	lockDB   = flag.Bool("lock", false, "instead of signalling the server, hold the workspace's SQLite write lock from another connection (forces commit failures)")
	seed     = flag.Uint64("seed", uint64(time.Now().UnixNano()), "random seed (fault schedule and workload)")
	scenario = flag.String("scenario", "", "run a targeted scenario instead: restore | evict")
	keep     = flag.Bool("keep", false, "keep the work dir qtchaos made even when the run passes")
)

// madeDir is the work dir qtchaos created itself; empty when -dir was given,
// which is never removed.
var madeDir string

// cur is the running server, stopped by quit before the work dir goes.
var cur atomic.Pointer[server]

var quitOnce sync.Once

// quit stops the server and exits. The work dir qtchaos made is removed
// unless keepDir, -keep or a recorded failure asks to keep it for inspection.
func quit(code int, keepDir bool) {
	quitOnce.Do(func() {
		if s := cur.Load(); s != nil {
			s.stop()
			s.mu.Lock()
			d := s.done
			s.mu.Unlock()
			if d != nil {
				<-d
			}
		}
		if madeDir != "" {
			if keepDir || *keep || failures.Load() > 0 {
				fmt.Println("work dir kept:", madeDir)
			} else {
				// In-process goroutines (follower, watcher) may still be
				// writing on an interrupt; retry briefly.
				var err error
				for i := 0; i < 5; i++ {
					if err = os.RemoveAll(madeDir); err == nil {
						break
					}
					time.Sleep(100 * time.Millisecond)
				}
				if err != nil {
					fmt.Fprintln(os.Stderr, "qtchaos: removing work dir:", err)
				}
			}
		}
		os.Exit(code)
	})
	select {} // another goroutine is exiting
}

var failures atomic.Int64

func failf(format string, a ...any) {
	failures.Add(1)
	fmt.Printf("FAIL: "+format+"\n", a...)
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "qtchaos:", err)
		quit(2, true)
	}
}

func main() {
	flag.Parse()
	if *dir == "" {
		d, err := os.MkdirTemp("", "qtchaos-")
		must(err)
		*dir, madeDir = d, d
	}
	sigc := make(chan os.Signal, 1)
	signal.Notify(sigc, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigc
		fmt.Println("\ninterrupted")
		quit(130, false)
	}()
	fmt.Println("work dir:", *dir, "seed:", *seed)
	data := filepath.Join(*dir, "data")
	bin, err := filepath.Abs(*qtBin)
	must(err)

	// --- bootstrap -----------------------------------------------------------
	var ws struct {
		ID string `json:"id"`
	}
	must(json.Unmarshal(run(bin, "admin", "--data", data, "workspace", "add", "chaos"), &ws))
	var tok struct {
		Token string `json:"token"`
	}
	must(json.Unmarshal(run(bin, "admin", "--data", data, "token", "add", "chaos", "chaos-admin", "--scope", "admin"), &tok))

	srv := &server{bin: bin, data: data, addr: freeAddr(), log: filepath.Join(*dir, "server.log")}
	cur.Store(srv)
	srv.start()
	// Two projects (there is no default): creates alternate between them and
	// batches depend across them, so recovery covers per-project numbering.
	for _, p := range projects {
		must(client.New("http://"+srv.addr, tok.Token).Do(context.Background(), "POST", "/v1/projects", map[string]string{"prefix": p, "name": "chaos " + p}, nil))
	}

	switch *scenario {
	case "restore":
		scenarioRestore(srv, tok.Token, ws.ID)
		quit(0, false)
	case "evict":
		scenarioEvict(srv, tok.Token)
		quit(0, false)
	}

	wp := newProxy(srv.addr) // writers + watcher
	rp := newProxy(srv.addr) // follower
	direct := client.New("http://"+srv.addr, tok.Token)
	direct.HTTP.Timeout = 30 * time.Second

	ctx, stopChaos := context.WithCancel(context.Background())
	var wg sync.WaitGroup

	// --- workload ------------------------------------------------------------
	led := &ledger{created: map[string]string{}, comments: map[string]string{}, versions: map[string]uint64{}}
	for i := 0; i < *writers; i++ {
		// Agent tokens come from qt admin, as an operator mints them:
		// tokens don't mint tokens (T-169).
		var res struct {
			Token string `json:"token"`
		}
		must(json.Unmarshal(run(bin, "admin", "--data", data, "token", "add", "chaos", fmt.Sprintf("agent-%d", i), "--scope", "write"), &res))
		c := client.New("http://"+wp.addr(), res.Token)
		c.HTTP.Timeout = 5 * time.Second
		w := &writer{c: c, admin: client.New("http://"+wp.addr(), tok.Token), led: led, rnd: rand.New(rand.NewPCG(*seed, uint64(i))), name: fmt.Sprintf("agent-%d", i)}
		w.admin.HTTP.Timeout = 5 * time.Second
		wg.Add(1)
		go func() { defer wg.Done(); w.loop(ctx) }()
	}

	// --- SSE watcher ---------------------------------------------------------
	wat := &watcher{c: client.New("http://"+wp.addr(), tok.Token)}
	watchCtx, stopWatch := context.WithCancel(context.Background())
	var wwg sync.WaitGroup
	wwg.Add(1)
	go func() { defer wwg.Done(); wat.loop(watchCtx) }()

	// --- follower ------------------------------------------------------------
	fol := newFollower(client.New("http://"+rp.addr(), tok.Token))
	folCtx, stopFol := context.WithCancel(context.Background())
	var fwg sync.WaitGroup
	fwg.Add(1)
	go func() { defer fwg.Done(); fol.loop(folCtx, ctx) }()

	// --- faults --------------------------------------------------------------
	wp.faults.Store(true)
	rp.faults.Store(true)
	stats := map[string]int{}
	deadline := time.Now().Add(*duration)
	frnd := rand.New(rand.NewPCG(*seed, 42))
	for time.Now().Before(deadline) {
		time.Sleep(time.Duration(500+frnd.IntN(2500)) * time.Millisecond)
		if *lockDB {
			stats["lock 6s"]++
			holdLock(filepath.Join(data, "tenants", ws.ID+".db"), 6*time.Second)
			continue
		}
		if *noKill {
			continue
		}
		switch k := frnd.IntN(10); {
		case k < 5:
			stats["kill -9"]++
			srv.signal(syscall.SIGKILL)
			srv.wait()
			time.Sleep(time.Duration(frnd.IntN(500)) * time.Millisecond)
			srv.start()
		case k < 7:
			stats["sigterm"]++
			srv.signal(syscall.SIGTERM)
			srv.wait()
			srv.start()
		case k < 9:
			stats["sigstop 2s"]++
			srv.signal(syscall.SIGSTOP)
			time.Sleep(2 * time.Second)
			srv.signal(syscall.SIGCONT)
		default:
			stats["none"]++
		}
	}
	stopChaos()
	wg.Wait()
	wp.faults.Store(false)
	rp.faults.Store(false)
	fmt.Printf("faults: %v, follower restarts: %d\n", stats, fol.restarts.Load())
	fmt.Printf("acked: %d creates, %d comments, %d updates; writer retries: %d; unacked (gave up): %d\n",
		len(led.created), len(led.comments), led.updates, led.retries.Load(), led.gaveUp.Load())

	// --- checks --------------------------------------------------------------
	// Leases abandoned by writers expire on a timer and keep appending
	// events; wait until the log is quiet so every check sees one state.
	bg := context.Background()
	var last uint64
	for stable := 0; stable < 10; {
		cur, err := direct.Changes(bg, nil, 0, 0)
		must(err)
		if cur.Cursor == last {
			stable++
		} else {
			stable, last = 0, cur.Cursor
		}
		time.Sleep(time.Second)
	}
	fmt.Println("server cursor (quiescent):", last)

	rp2 := checkFeed(bg, direct, last)
	checkLedger(bg, direct, led, rp2)

	// Watcher must catch up and have seen every seq once.
	waitFor("watcher", func() bool { return wat.last.Load() >= last }, 30*time.Second)
	stopWatch()
	wwg.Wait()
	wat.check(last)

	// The follower must catch up and match the server.
	waitFor("follower", func() bool { return fol.Cursor() >= last }, 30*time.Second)
	stopFol()
	fwg.Wait()
	if err := fol.Err(); err != nil {
		failf("follower stopped with error: %v", err)
	} else {
		compareFollower(bg, direct, fol, rp2)
	}

	srv.signal(syscall.SIGTERM)
	srv.wait()
	out, err := exec.Command(bin, "admin", "--data", data, "verify", ws.ID).CombinedOutput()
	fmt.Printf("admin verify: %s", out)
	if err != nil {
		failf("admin verify: %v", err)
	}
	if n := failures.Load(); n > 0 {
		fmt.Printf("\n%d FAILURES (logs in %s)\n", n, *dir)
		quit(1, true)
	}
	fmt.Println("\nPASS")
	quit(0, false)
}

func waitFor(what string, ok func() bool, d time.Duration) {
	end := time.Now().Add(d)
	for !ok() {
		if time.Now().After(end) {
			failf("%s did not catch up within %s", what, d)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func run(bin string, args ...string) []byte {
	out, err := exec.Command(bin, args...).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			must(fmt.Errorf("%v: %v: %s", args, err, ee.Stderr))
		}
		must(err)
	}
	return out
}

func freeAddr() string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(err)
	defer l.Close()
	return l.Addr().String()
}

// --- server process --------------------------------------------------------------

type server struct {
	bin, data, addr, log string
	mu                   sync.Mutex
	cmd                  *exec.Cmd
	done                 chan struct{}
}

func (s *server) start() {
	lf, err := os.OpenFile(s.log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	must(err)
	cmd := exec.Command(s.bin, "serve", "--data", s.data, "--addr", s.addr, "--internal-addr", "",
		"--sync", *syncMode, "--idle-evict", "3s", "--backup-dir", filepath.Join(filepath.Dir(s.data), "backups"), "--backup-every", "2s")
	cmd.Stdout, cmd.Stderr = lf, lf
	must(cmd.Start())
	done := make(chan struct{})
	go func() { cmd.Wait(); lf.Close(); close(done) }()
	s.mu.Lock()
	s.cmd, s.done = cmd, done
	s.mu.Unlock()
	for i := 0; i < 200; i++ {
		if r, err := http.Get("http://" + s.addr + "/healthz"); err == nil {
			r.Body.Close()
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	must(fmt.Errorf("qt serve did not start; see %s", s.log))
}

func (s *server) signal(sig os.Signal) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cmd != nil && s.cmd.Process != nil {
		s.cmd.Process.Signal(sig)
	}
}

func (s *server) wait() {
	s.mu.Lock()
	d := s.done
	s.mu.Unlock()
	select {
	case <-d:
	case <-time.After(15 * time.Second):
		failf("qt serve did not exit within 15s of a signal")
		s.signal(syscall.SIGKILL)
		<-d
	}
}

func (s *server) stop() {
	s.signal(syscall.SIGCONT)
	s.signal(syscall.SIGKILL)
}

// --- fault-injecting TCP proxy -----------------------------------------------

type proxy struct {
	ln       net.Listener
	upstream string
	faults   atomic.Bool
	seq      atomic.Uint64
}

func newProxy(upstream string) *proxy {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(err)
	p := &proxy{ln: ln, upstream: upstream}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.handle(c)
		}
	}()
	return p
}

func (p *proxy) addr() string { return p.ln.Addr().String() }

func (p *proxy) handle(c net.Conn) {
	defer c.Close()
	u, err := net.DialTimeout("tcp", p.upstream, 2*time.Second)
	if err != nil {
		return
	}
	defer u.Close()
	r := rand.New(rand.NewPCG(p.seq.Add(1), 99))
	var delay time.Duration
	cutAfter := int64(-1) // bytes upstream→client before cutting
	if p.faults.Load() {
		switch k := r.IntN(100); {
		case k < 10:
			delay = time.Duration(r.IntN(200)) * time.Millisecond
		case k < 18:
			cutAfter = int64(r.IntN(4096))
		case k < 22:
			return // reset before anything is forwarded
		case k < 60:
			// Kill the (keep-alive / streaming) connection at a random
			// moment, whatever is in flight.
			life := time.Duration(r.IntN(3000)) * time.Millisecond
			t := time.AfterFunc(life, func() {
				if tc, ok := c.(*net.TCPConn); ok {
					tc.SetLinger(0)
				}
				c.Close()
				u.Close()
			})
			defer t.Stop()
		}
	}
	go func() {
		io.Copy(u, c)
		u.(*net.TCPConn).CloseWrite()
	}()
	buf := make([]byte, 2048)
	var sent int64
	for {
		n, err := u.Read(buf)
		if n > 0 {
			if delay > 0 && p.faults.Load() {
				time.Sleep(delay)
			}
			chunk := buf[:n]
			if cutAfter >= 0 && sent+int64(n) > cutAfter {
				c.Write(chunk[:cutAfter-sent])
				if tc, ok := c.(*net.TCPConn); ok {
					tc.SetLinger(0) // RST, not FIN
				}
				return
			}
			if _, err := c.Write(chunk); err != nil {
				return
			}
			sent += int64(n)
		}
		if err != nil {
			return
		}
	}
}

// --- writers -------------------------------------------------------------------

type ledger struct {
	mu       sync.Mutex
	created  map[string]string // id → unique title (acked creates)
	comments map[string]string // unique body → ticket id (acked comments)
	versions map[string]uint64 // id → highest acked version
	updates  int
	ids      []string
	retries  atomic.Int64
	gaveUp   atomic.Int64
	titles   sync.Map // every title ever attempted
	bodies   sync.Map // every comment body ever attempted
}

func (l *ledger) pick(r *rand.Rand) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.ids) == 0 {
		return ""
	}
	return l.ids[r.IntN(len(l.ids))]
}

func (l *ledger) version(id string, v uint64) {
	l.mu.Lock()
	if v > l.versions[id] {
		l.versions[id] = v
	}
	l.updates++
	l.mu.Unlock()
}

type writer struct {
	c, admin *client.Client
	led      *ledger
	rnd      *rand.Rand
	name     string
	n        int
}

// do sends one write, retrying with the same idempotency key until it gets
// a definite answer. ok=false means the server definitively rejected it.
func (w *writer) do(ctx context.Context, c *client.Client, method, path string, in any, out any) (ok bool) {
	key := fmt.Sprintf("%s-%d-%d", w.name, w.n, w.rnd.Uint64())
	w.n++
	end := time.Now().Add(45 * time.Second)
	for attempt := 0; ; attempt++ {
		var raw json.RawMessage
		err := c.Do(context.Background(), method, path, in, &raw, client.Req{Idem: key})
		if err == nil {
			if out != nil {
				if err := json.Unmarshal(raw, out); err != nil {
					failf("%s %s: undecodable success body %q: %v", method, path, raw, err)
					return false
				}
			}
			return true
		}
		var ae *client.Error
		if errors.As(err, &ae) && ae.Status < 500 && ae.API.Code != "unavailable" && ae.API.Code != "http_"+fmt.Sprint(ae.Status) {
			return false // definite rejection (conflict, invalid, not found...)
		}
		if time.Now().After(end) {
			w.led.gaveUp.Add(1)
			failf("%s %s never acknowledged after %d attempts: %v", method, path, attempt, err)
			return false
		}
		w.led.retries.Add(1)
		time.Sleep(time.Duration(20+w.rnd.IntN(200)) * time.Millisecond)
	}
}

var labels = []string{"area:api", "area:ui", "area:db", "kind:bug", "kind:feat", "p:hot"}

// projects are the workspace's, created at bootstrap.
var projects = []string{"CA", "CB"}

func (w *writer) loop(ctx context.Context) {
	for ctx.Err() == nil {
		id := w.led.pick(w.rnd)
		switch k := w.rnd.IntN(100); {
		case k < 25 || id == "":
			title := fmt.Sprintf("%s create %d %x", w.name, w.n, w.rnd.Uint32())
			w.led.titles.Store(title, true)
			in := map[string]any{"project": projects[w.rnd.IntN(len(projects))], "title": title, "body": "chaos", "labels": []string{labels[w.rnd.IntN(len(labels))]}, "priority": w.rnd.IntN(4)}
			if id != "" && w.rnd.IntN(3) == 0 {
				in["depends_on"] = []string{id}
			}
			if id2 := w.led.pick(w.rnd); id2 != "" && w.rnd.IntN(4) == 0 {
				in["parent"] = id2
			}
			var res client.WriteResult
			if w.do(ctx, w.c, "POST", "/v1/tickets", in, &res) {
				w.led.mu.Lock()
				w.led.created[res.ID] = title
				w.led.ids = append(w.led.ids, res.ID)
				w.led.mu.Unlock()
				w.led.version(res.ID, res.Version)
			}
		case k < 45:
			var res struct {
				Ticket *client.Ticket `json:"ticket"`
			}
			if w.do(ctx, w.c, "POST", "/v1/claim", map[string]any{"ttl": "5s"}, &res) && res.Ticket != nil {
				t := res.Ticket
				switch w.rnd.IntN(4) {
				case 0, 1:
					var wr client.WriteResult
					if w.do(ctx, w.c, "POST", "/v1/tickets/"+t.ID+"/complete", nil, &wr) {
						w.led.version(t.ID, wr.Version)
					}
				case 2:
					w.do(ctx, w.c, "POST", "/v1/tickets/"+t.ID+"/release", nil, nil)
				default:
					w.do(ctx, w.c, "POST", "/v1/tickets/"+t.ID+"/heartbeat", nil, nil) // renews by the claim's 5s
					// ...and abandon it: the lease must expire on its own.
				}
			}
		case k < 65:
			in := map[string]any{"priority": w.rnd.IntN(4), "add_labels": []string{labels[w.rnd.IntN(len(labels))]}}
			if w.rnd.IntN(3) == 0 {
				in["meta"] = map[string]any{"n": w.rnd.IntN(100)}
			}
			if w.rnd.IntN(4) == 0 {
				in["title"] = fmt.Sprintf("renamed %x", w.rnd.Uint32())
			}
			var wr client.WriteResult
			if w.do(ctx, w.c, "PATCH", "/v1/tickets/"+id, in, &wr) {
				w.led.version(id, wr.Version)
			}
		case k < 80:
			body := fmt.Sprintf("%s comment %d %x", w.name, w.n, w.rnd.Uint64())
			w.led.bodies.Store(body, true)
			if w.do(ctx, w.c, "POST", "/v1/tickets/"+id+"/comments", map[string]any{"body": body}, nil) {
				w.led.mu.Lock()
				w.led.comments[body] = id
				w.led.mu.Unlock()
			}
		case k < 90:
			// Atomic batch with temp refs and a dependency between them.
			a := fmt.Sprintf("%s batch-a %d %x", w.name, w.n, w.rnd.Uint32())
			b := fmt.Sprintf("%s batch-b %d %x", w.name, w.n, w.rnd.Uint32())
			w.led.titles.Store(a, true)
			w.led.titles.Store(b, true)
			ops := []map[string]any{
				{"op": "create", "ref": "$a", "project": projects[0], "title": a},
				{"op": "create", "ref": "$b", "project": projects[1], "title": b, "depends_on": []string{"$a"}},
				{"op": "update", "id": id, "add_depends_on": []string{"$b"}},
			}
			var res struct {
				Refs map[string]string `json:"refs"`
			}
			if w.do(ctx, w.c, "POST", "/v1/batch", map[string]any{"ops": ops}, &res) {
				w.led.mu.Lock()
				w.led.created[res.Refs["$a"]] = a
				w.led.created[res.Refs["$b"]] = b
				w.led.ids = append(w.led.ids, res.Refs["$a"], res.Refs["$b"])
				w.led.mu.Unlock()
			}
		case k < 95:
			w.do(ctx, w.c, "POST", "/v1/tickets/"+id+"/advance", nil, nil)
		case k < 97:
			// Admin: rewrite the status list (adds/removes a custom status).
			sts := []map[string]any{
				{"name": "backlog", "category": "backlog"}, {"name": "todo", "category": "todo"},
				{"name": "in_progress", "category": "active"}, {"name": "in_review", "category": "active"},
				{"name": "done", "category": "done"}, {"name": "cancelled", "category": "cancelled"},
			}
			if w.rnd.IntN(2) == 0 {
				sts = append(sts, map[string]any{"name": "qa", "category": "active", "position": 9, "satisfies_deps": true})
			}
			w.do(ctx, w.admin, "PUT", "/v1/statuses", map[string]any{"statuses": sts}, nil)
		default:
			w.do(ctx, w.admin, "POST", "/v1/labels", map[string]any{"labels": []string{fmt.Sprintf("x:%d", w.rnd.IntN(50))}}, nil)
		}
	}
}

// --- SSE watcher ---------------------------------------------------------------

type watcher struct {
	c    *client.Client
	mu   sync.Mutex
	seen []uint64
	last atomic.Uint64
	reco int
	log  []string
}

func (w *watcher) loop(ctx context.Context) {
	for ctx.Err() == nil {
		q := url.Values{"since": {fmt.Sprint(w.last.Load())}}
		got := 0
		t0 := time.Now()
		err := w.c.Watch(ctx, q, func(e client.Event) error {
			got++
			w.mu.Lock()
			w.seen = append(w.seen, e.Seq)
			w.mu.Unlock()
			if e.Seq > w.last.Load() {
				w.last.Store(e.Seq)
			}
			return nil
		})
		w.mu.Lock()
		w.log = append(w.log, fmt.Sprintf("%s since=%s got=%d after %s err=%v", t0.Format("15:04:05.000"), q.Get("since"), got, time.Since(t0).Round(time.Millisecond), err))
		w.mu.Unlock()
		w.reco++
		time.Sleep(50 * time.Millisecond)
	}
}

func (w *watcher) check(last uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	fmt.Printf("watcher: %d events over %d connections\n", len(w.seen), w.reco)
	for i, s := range w.seen {
		if s != uint64(i+1) {
			failf("watcher: event #%d has seq %d (want %d): gap, duplicate or reorder", i+1, s, i+1)
			return
		}
	}
	if uint64(len(w.seen)) != last {
		failf("watcher saw %d events, server has %d", len(w.seen), last)
		for _, l := range w.log[max(0, len(w.log)-8):] {
			fmt.Println("  watch:", l)
		}
	}
}

// --- follower ------------------------------------------------------------------

// follower follows /v1/changes into an in-memory engine, as any client
// keeping a local copy must: resume from its cursor and since_ts, start over
// from 0 on cursor_reset, and back off on other errors.
type follower struct {
	c        *client.Client
	mu       sync.Mutex
	rp       *engine.Replayer
	cur      uint64
	curTS    time.Time // timestamp of the event at cur
	err      error     // an event that wouldn't apply; stops the follower
	restarts atomic.Int32
}

func newFollower(c *client.Client) *follower { return &follower{c: c, rp: engine.NewReplayer()} }

func (f *follower) Cursor() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cur
}

func (f *follower) Err() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.err
}

// run follows the feed until ctx ends or an event fails to apply.
func (f *follower) run(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		f.mu.Lock()
		cur, curTS := f.cur, f.curTS
		f.mu.Unlock()
		ch, err := f.c.ChangesAt(ctx, &cur, curTS, 30*time.Second, 1000)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if client.Code(err) == model.CodeCursorReset {
				f.mu.Lock()
				f.rp, f.cur, f.curTS = engine.NewReplayer(), 0, time.Time{}
				f.mu.Unlock()
				continue
			}
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		backoff = time.Second
		f.mu.Lock()
		for _, ce := range ch.Events {
			if ce.Seq <= f.cur {
				continue
			}
			// The feed carries ids only; the replayer resolves them.
			e := model.Event{Seq: ce.Seq, TS: ce.TS, Actor: ce.Actor, Type: ce.Type, ID: ce.ID, Payload: ce.Data}
			if err := f.rp.Apply(e); err != nil {
				f.err = fmt.Errorf("apply seq %d: %w", e.Seq, err)
				f.mu.Unlock()
				return
			}
			f.cur, f.curTS = e.Seq, e.TS
		}
		f.mu.Unlock()
	}
}

// loop runs the follower until done; while chaos is live it is stopped at
// random and restarted, resuming from its in-memory cursor.
func (f *follower) loop(done, chaos context.Context) {
	rnd := rand.New(rand.NewPCG(5, 5))
	for done.Err() == nil && f.Err() == nil {
		ctx, cancel := context.WithCancel(done)
		stopped := make(chan struct{})
		go func() { f.run(ctx); close(stopped) }()
		var life <-chan time.Time
		if chaos.Err() == nil {
			life = time.After(time.Duration(300+rnd.IntN(3000)) * time.Millisecond)
		}
		select {
		case <-life:
			cancel()
			<-stopped
			f.restarts.Add(1)
		case <-stopped: // done, or an apply error
			cancel()
		}
	}
}

// --- checks --------------------------------------------------------------------

// checkFeed reads the whole change feed, asserts seqs are contiguous, and
// replays it (the same path a fresh follower takes).
func checkFeed(ctx context.Context, c *client.Client, last uint64) *engine.Replayer {
	rp := engine.NewReplayer()
	var cursor uint64
	for cursor < last {
		cur := cursor
		ch, err := c.Changes(ctx, &cur, 0, 1000)
		must(err)
		if len(ch.Events) == 0 {
			failf("feed: no events after %d but server cursor is %d", cursor, last)
			break
		}
		for _, ce := range ch.Events {
			if ce.Seq != cursor+1 {
				failf("feed: seq %d follows %d", ce.Seq, cursor)
				return rp
			}
			// The feed carries ids only; the replayer resolves them.
			e := model.Event{Seq: ce.Seq, TS: ce.TS, Actor: ce.Actor, Type: ce.Type, ID: ce.ID, Payload: ce.Data}
			if err := rp.Apply(e); err != nil {
				failf("feed replay: %v", err)
				return rp
			}
			cursor = ce.Seq
		}
	}
	fmt.Printf("feed: %d contiguous events replayed\n", cursor)
	return rp
}

func getJSON(ctx context.Context, c *client.Client, path string) (json.RawMessage, error) {
	var raw json.RawMessage
	err := c.Do(ctx, "GET", path, nil, &raw)
	return raw, err
}

func checkLedger(ctx context.Context, c *client.Client, led *ledger, rp *engine.Replayer) {
	titles := map[string]int{}
	n := uint32(0)
	for _, id := range ticketIDs(rp.State()) {
		n++
		var t struct {
			Title   string `json:"title"`
			Version uint64 `json:"version"`
		}
		raw, err := getJSON(ctx, c, "/v1/tickets/"+id+"?fields=title,version")
		if err != nil {
			failf("get %s: %v", id, err)
			continue
		}
		json.Unmarshal(raw, &t)
		titles[t.Title]++
		if v, ok := led.versions[id]; ok && t.Version < v {
			failf("%s: version %d < acknowledged %d (lost write)", id, t.Version, v)
		}
		if want, ok := led.created[id]; ok && !strings.HasPrefix(want, "renamed") && t.Title != want && !strings.HasPrefix(t.Title, "renamed") {
			failf("%s: title %q, acked create had %q", id, t.Title, want)
		}
	}
	for id := range led.created {
		if n, err := rp.State().Resolve(id); err != nil || !rp.State().Exists(n) {
			failf("acked create %s missing", id)
		}
	}
	dups := 0
	led.titles.Range(func(k, _ any) bool {
		if titles[k.(string)] > 1 {
			dups++
			if dups <= 5 {
				failf("title %q created %d times (idempotency broken)", k, titles[k.(string)])
			}
		}
		return true
	})
	bodies := map[string]int{}
	for _, cm := range rp.Comments {
		bodies[cm.Body]++
	}
	for b, id := range led.comments {
		if bodies[b] != 1 {
			failf("acked comment on %s present %d times", id, bodies[b])
		}
	}
	for b, k := range bodies {
		if k > 1 {
			failf("comment %q stored %d times", b, k)
		}
	}
	fmt.Printf("ledger: %d tickets checked, %d comments, %d duplicate titles\n", n, len(rp.Comments), dups)
}

// compareFollower renders the follower's state with the calls the server's
// read handlers make and compares each with the server's response.
func compareFollower(ctx context.Context, c *client.Client, f *follower, rp *engine.Replayer) {
	type probe struct {
		path  string
		local func(s *engine.State) (any, error)
	}
	query := func(path string) probe {
		u, _ := url.Parse(path)
		return probe{path, func(s *engine.State) (any, error) {
			q, _, err := engine.ParseQueryValues(u.Query())
			if err != nil {
				return nil, err
			}
			return s.Run(q)
		}}
	}
	probes := []probe{
		{"/v1/vocabulary", func(s *engine.State) (any, error) {
			v := map[string]any{"projects": s.Projects(), "statuses": s.Statuses(), "labels": s.Labels(), "settings": s.Settings()}
			if ms := s.MemberNames(); len(ms) > 0 {
				v["members"] = ms // like the server's, omitted when empty
			}
			return v, nil
		}},
		query("/v1/tickets?ready=true&limit=1000"),
		query("/v1/tickets?limit=1000&fields=all"),
		query("/v1/tickets?category=active&limit=1000"),
	}
	for _, id := range ticketIDs(rp.State()) {
		probes = append(probes,
			probe{"/v1/tickets/" + id + "?fields=all", func(s *engine.State) (any, error) {
				n, err := s.Resolve(id)
				if err != nil {
					return nil, err
				}
				v, err := s.Get(n, engine.AllFields)
				// Get leaves comments to the store; the replayer has them.
				for _, cm := range f.rp.Comments {
					if cm.N == n {
						v.Comments = append(v.Comments, cm)
					}
				}
				return v, err
			}},
			probe{"/v1/plan/" + id, func(s *engine.State) (any, error) {
				n, err := s.Resolve(id)
				if err != nil {
					return nil, err
				}
				return s.Plan(n)
			}})
	}
	norm := func(b []byte) string {
		var v any
		json.Unmarshal(b, &v)
		out, _ := json.Marshal(v)
		return string(out)
	}
	errJSON := func(err error) []byte {
		code := client.Code(err)
		if me, ok := err.(*model.Error); ok {
			code = me.Code
		}
		return []byte(fmt.Sprintf(`{"error":%q}`, code))
	}
	diffs := 0
	for _, p := range probes {
		want, err := getJSON(ctx, c, p.path)
		if err != nil {
			want = errJSON(err)
		}
		f.mu.Lock()
		v, err := p.local(f.rp.State())
		f.mu.Unlock()
		got := errJSON(err)
		if err == nil {
			got, _ = json.Marshal(v)
		}
		if norm(want) != norm(got) {
			diffs++
			if diffs <= 5 {
				failf("follower differs on %s\n  server:   %.300s\n  follower: %.300s", p.path, norm(want), norm(got))
			}
		}
	}
	fmt.Printf("follower: compared %d endpoints, %d differ\n", len(probes), diffs)
}

// ticketIDs lists every live ticket id in st.
func ticketIDs(st *engine.State) []string {
	var out []string
	for n := uint32(1); uint64(len(out)) < st.Count() && n < 1<<24; n++ {
		if st.Exists(n) {
			out = append(out, st.TicketID(n))
		}
	}
	return out
}

// holdLock takes the database write lock from a second connection, as an
// operator poking the live file with sqlite3 would.
func holdLock(path string, d time.Duration) {
	db, err := sql.Open("sqlite3", "file:"+path+"?_busy_timeout=10000&_txlock=immediate")
	must(err)
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		fmt.Println("lock: begin:", err)
		return
	}
	time.Sleep(d)
	tx.Rollback()
}

// startFollower runs a follower without restarts; stop cancels it and
// waits for it to return.
func startFollower(c *client.Client) (f *follower, stop func()) {
	f = newFollower(c)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { f.run(ctx); close(stopped) }()
	return f, func() { cancel(); <-stopped }
}

func cursorOf(c *client.Client) uint64 {
	ch, err := c.Changes(context.Background(), nil, 0, 0)
	must(err)
	return ch.Cursor
}

func creates(c *client.Client, n int, tag string) {
	for i := 0; i < n; i++ {
		_, err := c.Create(context.Background(), map[string]any{"project": projects[i%len(projects)], "title": fmt.Sprintf("%s %d", tag, i)})
		must(err)
	}
}

// scenarioRestore: the server is restored from an older snapshot (disaster
// recovery, or --sync normal after power loss) while a follower that had
// seen newer events keeps running.
func scenarioRestore(srv *server, token, wsID string) {
	c := client.New("http://"+srv.addr, token)
	r, stop := startFollower(c)
	creates(c, 20, "before-backup")
	snap := filepath.Join(*dir, "snap.db")
	run(srv.bin, "admin", "--data", srv.data, "backup", wsID, snap)
	s1 := cursorOf(c)
	creates(c, 20, "lost-after-backup")
	s2 := cursorOf(c)
	waitFor("follower", func() bool { return r.Cursor() >= s2 }, 10*time.Second)
	fmt.Printf("backup at seq %d; server+follower then reached %d\n", s1, s2)

	srv.signal(syscall.SIGTERM)
	srv.wait()
	db := filepath.Join(srv.data, "tenants", wsID+".db")
	os.Remove(db + "-wal")
	os.Remove(db + "-shm")
	b, err := os.ReadFile(snap)
	must(err)
	must(os.WriteFile(db, b, 0o640))
	srv.start()
	fmt.Println("server restored from backup; cursor now", cursorOf(c))

	creates(c, 30, "after-restore")
	s3 := cursorOf(c)
	time.Sleep(3 * time.Second)
	stop()
	fmt.Printf("server cursor %d, follower cursor %d, follower error: %v\n", s3, r.Cursor(), r.Err())
	rp := checkFeed(context.Background(), c, s3)
	compareFollower(context.Background(), c, r, rp)
	if failures.Load() > 0 {
		quit(1, true)
	}
	fmt.Println("PASS")
}

// scenarioEvict: the workspace goes idle and is unloaded while a follower
// is long-polling it; a later write must still reach the follower promptly.
func scenarioEvict(srv *server, token string) {
	c := client.New("http://"+srv.addr, token)
	r, stop := startFollower(c)
	defer stop()
	creates(c, 5, "warm")
	waitFor("follower", func() bool { return r.Cursor() >= cursorOf(c) }, 10*time.Second)
	fmt.Println("idle for 65s so the workspace is evicted under the follower's long-poll...")
	time.Sleep(65 * time.Second)
	b, _ := os.ReadFile(srv.log)
	fmt.Println("evicted:", bytes.Contains(b, []byte("workspace evicted")))
	creates(c, 1, "after-evict")
	want := cursorOf(c)
	t0 := time.Now()
	waitFor("follower after eviction", func() bool { return r.Cursor() >= want }, 45*time.Second)
	lag := time.Since(t0)
	fmt.Printf("follower saw the post-eviction write after %s\n", lag.Round(time.Millisecond))
	if lag > 5*time.Second {
		failf("follower lagged %s behind a write after idle eviction", lag.Round(time.Millisecond))
	}
	b, _ = os.ReadFile(srv.log)
	for _, l := range strings.Split(string(b), "\n") {
		if strings.Contains(l, `"level":"ERROR"`) || strings.Contains(l, `"level":"WARN"`) {
			fmt.Println("log:", l)
		}
	}
	if failures.Load() > 0 {
		quit(1, true)
	}
	fmt.Println("PASS")
}
