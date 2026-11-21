// Writer hand-off for `qt serve`: a deploy can start the next server on the
// same data directory before the old one has exited. The newcomer listens at
// once but waits for the data directory's writer lock before it opens
// anything, holding the requests it receives meanwhile; the old server
// drains, closes its workspaces and releases the lock, and the held requests
// are then served by the new one. Two processes never have the data open
// for write at the same time, and clients see a short delay, not an error.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"
)

// serverLockName is the writer lock in a server data directory.
const serverLockName = "server.lock"

// lockPoll is how often a waiting server retries the writer lock. flock has
// no timed or cancellable blocking form, so waiting is a non-blocking retry.
var lockPoll = 10 * time.Millisecond

// waitServerLock takes the exclusive flock on dataDir's server.lock,
// waiting while another server holds it, until ctx ends. The holder writes
// its pid and host (the pod name on Kubernetes) into the file so a waiting
// server can say whom it is waiting for. The lock is released when the
// returned file is closed, or by the kernel when the process dies.
func waitServerLock(ctx context.Context, dataDir string, log *slog.Logger) (*os.File, error) {
	path := filepath.Join(dataDir, serverLockName)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	logged := false
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			f.Close()
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
		if !logged {
			b, _ := io.ReadAll(io.LimitReader(f, 256))
			f.Seek(0, io.SeekStart)
			log.Info("another server holds the data directory; waiting for it to hand over", "lock", path, "holder", string(trimNL(b)))
			logged = true
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(lockPoll):
		}
	}
	host, _ := os.Hostname()
	if err := f.Truncate(0); err == nil {
		f.WriteAt(fmt.Appendf(nil, "pid %d host %s\n", os.Getpid(), host), 0)
	}
	if logged {
		log.Info("took over the data directory", "waited", time.Since(start).Round(time.Millisecond))
	}
	return f, nil
}

func trimNL(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	return b
}

// gate fronts the public listener. Until open it holds each request; a
// request still held when the hold window (counted from when the server
// started waiting) runs out gets a 503 instead. Its readiness answers the
// orchestrator's question "may I send traffic here?": yes while serving, and
// yes while waiting within the hold window, so a rolling deploy routes to the
// newcomer and then stops the old server, which hands over the lock. A server
// that waits longer than that is not in a hand-off (two replicas, say) and
// reports not ready, so traffic goes to the one that is serving.
type gate struct {
	hold     time.Duration
	since    time.Time
	opened   chan struct{}
	h        http.Handler // set before opened is closed
	draining atomic.Bool
}

func newGate(hold time.Duration) *gate {
	return &gate{hold: hold, since: time.Now(), opened: make(chan struct{})}
}

// open starts serving with h and releases every held request.
func (g *gate) open(h http.Handler) {
	g.h = h
	close(g.opened)
}

func (g *gate) isOpen() bool {
	select {
	case <-g.opened:
		return true
	default:
		return false
	}
}

func (g *gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !g.isOpen() {
		wait := time.Until(g.since.Add(g.hold))
		if wait <= 0 {
			g.unavailable(w)
			return
		}
		t := time.NewTimer(wait)
		select {
		case <-g.opened:
			t.Stop()
		case <-t.C:
			g.unavailable(w)
			return
		case <-r.Context().Done():
			t.Stop()
			return
		}
	}
	g.h.ServeHTTP(w, r)
}

func (g *gate) unavailable(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Retry-After", "1")
	w.WriteHeader(http.StatusServiceUnavailable)
	io.WriteString(w, `{"error":{"code":"unavailable","message":"the server is waiting for another server to hand over the data directory","hint":"retry shortly"}}`+"\n")
}

// readyz is the readiness probe (internal listener).
func (g *gate) readyz(w http.ResponseWriter, _ *http.Request) {
	switch {
	case g.draining.Load():
		http.Error(w, "draining", http.StatusServiceUnavailable)
	case g.isOpen():
		io.WriteString(w, "ok\n")
	case time.Since(g.since) < g.hold:
		io.WriteString(w, "waiting for the writer lock\n")
	default:
		http.Error(w, "waiting for the writer lock", http.StatusServiceUnavailable)
	}
}
