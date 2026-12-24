package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestGateHoldsThenServes(t *testing.T) {
	g := newGate(5 * time.Second)
	if code, body := probeReady(g.readyz); code != 200 || !strings.Contains(body, "waiting") {
		t.Fatalf("readyz while waiting = %d %q, want 200 waiting", code, body)
	}
	done := make(chan int)
	go func() {
		w := httptest.NewRecorder()
		g.ServeHTTP(w, httptest.NewRequest("GET", "/v1/me", nil))
		done <- w.Code
	}()
	select {
	case code := <-done:
		t.Fatalf("request answered %d before the gate opened", code)
	case <-time.After(50 * time.Millisecond):
	}
	g.open(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	if code := <-done; code != 204 {
		t.Fatalf("held request = %d, want 204 from the opened handler", code)
	}
	if code, _ := probeReady(g.readyz); code != 200 {
		t.Fatalf("readyz when open = %d", code)
	}
	g.draining.Store(true)
	if code, _ := probeReady(g.readyz); code != 503 {
		t.Fatalf("readyz while draining = %d, want 503", code)
	}
}

// A server that can't take over within the hold window isn't in a hand-off:
// it answers 503 and reports not ready, so traffic goes elsewhere.
func TestGateGivesUp(t *testing.T) {
	g := newGate(30 * time.Millisecond)
	w := httptest.NewRecorder()
	g.ServeHTTP(w, httptest.NewRequest("GET", "/v1/me", nil))
	if w.Code != 503 || w.Header().Get("Retry-After") == "" || !strings.Contains(w.Body.String(), `"unavailable"`) {
		t.Fatalf("after the hold = %d %v %q", w.Code, w.Header(), w.Body)
	}
	if code, _ := probeReady(g.readyz); code != 503 {
		t.Fatalf("readyz past the hold = %d, want 503", code)
	}
	g.open(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	if code, _ := probeReady(g.readyz); code != 200 {
		t.Fatalf("readyz once open = %d", code)
	}
}

func TestWaitServerLock(t *testing.T) {
	dir := t.TempDir()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	first, err := waitServerLock(context.Background(), dir, log)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := waitServerLock(ctx, dir, log); err == nil {
		t.Fatal("took a lock that is held")
	}
	got := make(chan error, 1)
	go func() {
		f, err := waitServerLock(context.Background(), dir, log)
		if f != nil {
			f.Close()
		}
		got <- err
	}()
	select {
	case <-got:
		t.Fatal("second waiter took the lock while the first held it")
	case <-time.After(50 * time.Millisecond):
	}
	first.Close()
	select {
	case err := <-got:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second waiter never took the released lock")
	}
}

// TestServeHandoff runs the deploy sequence with two real servers on one
// data directory: the newcomer holds a request until the old server is
// stopped, then serves it, along with what the old server wrote.
func TestServeHandoff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hand-off starts with SIGTERM to the old server, which Windows can't send to another process")
	}
	dir := t.TempDir()
	data := dir + "/data"
	if r := qtIn(t, dir, nil, "", "admin", "workspace", "add", "w", "--data", data); r.code != 0 {
		t.Fatal(r.err)
	}
	r := qtIn(t, dir, nil, "", "admin", "token", "add", "w", "agent", "--scope", "admin", "--data", data)
	var tok struct{ Token string }
	if err := json.Unmarshal([]byte(r.out), &tok); err != nil || tok.Token == "" {
		t.Fatalf("token add: %v %q %q", err, r.out, r.err)
	}

	old := startServe(t, data)
	old.waitReady(t)
	apiCall(t, old, tok.Token, "POST", "/v1/projects", `{"prefix":"T","name":"Main"}`, 201)
	apiCall(t, old, tok.Token, "POST", "/v1/tickets", `{"title":"written before the hand-off"}`, 201)

	next := startServe(t, data, "--handoff-hold", "20s")
	next.waitReady(t) // ready while waiting, so a rolling deploy routes to it
	if code, body := next.get("/readyz"); !strings.Contains(body, "waiting") {
		t.Fatalf("newcomer readyz = %d %q, want it waiting for the lock", code, body)
	}
	held := make(chan int, 1)
	go func() {
		held <- apiCall(t, next, tok.Token, "GET", "/v1/tickets/T-1", "", 0)
	}()
	select {
	case code := <-held:
		t.Fatalf("newcomer answered %d while the old server held the data", code)
	case <-time.After(300 * time.Millisecond):
	}

	old.stop(t)
	select {
	case code := <-held:
		if code != 200 {
			t.Fatalf("held request = %d, want 200", code)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("held request never completed after the old server exited")
	}
	if code, body := next.get("/readyz"); code != 200 || body != "ok\n" {
		t.Fatalf("newcomer readyz after take-over = %d %q", code, body)
	}
	next.stop(t)
	if logs := next.logs(); !strings.Contains(logs, "waiting for it to hand over") || !strings.Contains(logs, "took over the data directory") {
		t.Fatalf("newcomer logs lack the hand-off:\n%s", logs)
	}
}

type serveProc struct {
	cmd            *exec.Cmd
	addr, internal string
	mu             sync.Mutex
	stderr         bytes.Buffer
	exited         chan struct{}
}

func (p *serveProc) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stderr.Write(b)
}

func (p *serveProc) logs() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stderr.String()
}

func startServe(t *testing.T, data string, extra ...string) *serveProc {
	t.Helper()
	return startServeEnv(t, data, nil, extra...)
}

// startServeEnv is startServe with env (KEY=value) added to the server's.
func startServeEnv(t *testing.T, data string, env []string, extra ...string) *serveProc {
	t.Helper()
	p := &serveProc{addr: freeAddr(t), internal: freeAddr(t), exited: make(chan struct{})}
	args := append([]string{"serve", "--data", data, "--addr", p.addr, "--internal-addr", p.internal, "--no-ui"}, extra...)
	p.cmd = exec.Command(os.Args[0], args...)
	p.cmd.Env = append(append(os.Environ(), "CUTIE_TEST_MAIN=1", "GORACE=atexit_sleep_ms=0"), env...)
	p.cmd.Stderr = p
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { p.cmd.Wait(); close(p.exited) }()
	t.Cleanup(func() {
		p.cmd.Process.Kill()
		<-p.exited
	})
	return p
}

func (p *serveProc) waitReady(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if code, _ := p.get("/readyz"); code == 200 {
			return
		}
		select {
		case <-p.exited:
			t.Fatalf("qt serve exited:\n%s", p.logs())
		case <-time.After(20 * time.Millisecond):
		}
	}
	t.Fatalf("qt serve never became ready:\n%s", p.logs())
}

// get calls the internal listener.
func (p *serveProc) get(path string) (int, string) {
	resp, err := http.Get("http://" + p.internal + path)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (p *serveProc) stop(t *testing.T) {
	t.Helper()
	p.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-p.exited:
	case <-time.After(15 * time.Second):
		t.Fatalf("qt serve did not exit on SIGTERM:\n%s", p.logs())
	}
}

// apiCall makes an API request and returns its status; want, if set, is
// checked (apiCall is also used from goroutines, where it can't fail the test).
func apiCall(t *testing.T, p *serveProc, token, method, path, body string, want int) int {
	req, _ := http.NewRequest(method, "http://"+p.addr+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if want != 0 {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return 0
	}
	defer resp.Body.Close()
	if want != 0 && resp.StatusCode != want {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("%s %s = %d %s, want %d", method, path, resp.StatusCode, b, want)
	}
	return resp.StatusCode
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func probeReady(h http.HandlerFunc) (int, string) {
	w := httptest.NewRecorder()
	h(w, httptest.NewRequest("GET", "/readyz", nil))
	return w.Code, w.Body.String()
}
