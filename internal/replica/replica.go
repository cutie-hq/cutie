// Package replica keeps a local, read-only copy of a workspace by replaying
// the server's event stream into the same engine the server runs. Derived
// fields (ready, blocked_by, plan waves) are therefore exact, not cached.
//
// Events are appended to a local JSONL cache so restarts only fetch what
// changed. Reads are served over a unix socket by `qt sync`; the CLI uses
// it when it is connected and fresh.
package replica

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/client"
	"github.com/brendanstennett/quick-ticket/internal/engine"
	"github.com/brendanstennett/quick-ticket/internal/model"
)

// Paths returns the cache file and socket path for a server+token pair.
func Paths(baseURL, token string) (cache, socket string) {
	h := sha256.Sum256([]byte(baseURL + "\x00" + token))
	key := hex.EncodeToString(h[:8])
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		cacheDir = os.TempDir()
	}
	run := os.Getenv("XDG_RUNTIME_DIR")
	if run == "" {
		run = filepath.Join(os.TempDir(), fmt.Sprintf("qt-%d", os.Getuid()))
	}
	return filepath.Join(cacheDir, "qt", key+".jsonl"), filepath.Join(run, "qt", key+".sock")
}

type Replica struct {
	c     *client.Client
	cache string
	log   *slog.Logger

	mu       sync.RWMutex
	rp       *engine.Replayer
	cursor   uint64
	cursorTS time.Time // timestamp of the event at cursor
	syncedAt atomic.Int64
	online   atomic.Bool
}

// Open loads the local event cache (if any) into a fresh engine.
func Open(c *client.Client, cachePath string, log *slog.Logger) (*Replica, error) {
	r := &Replica{c: c, cache: cachePath, log: log, rp: engine.NewReplayer()}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o700); err != nil {
		return nil, err
	}
	f, err := os.Open(cachePath)
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// good is the byte offset just past the last complete, applied line.
	// Anything after it (a line torn by a crash mid-write) is cut off so
	// later appends start on a clean line boundary.
	var good int64
	rd := bufio.NewReaderSize(f, 1<<20)
	for {
		line, err := rd.ReadBytes('\n')
		if err != nil {
			break // EOF; a partial line without '\n' is torn
		}
		var e model.Event
		if json.Unmarshal(line, &e) != nil {
			break
		}
		if err := r.rp.Apply(e); err != nil {
			// Cache is inconsistent with itself; start over from the server.
			r.log.Warn("replica cache invalid, resyncing", "err", err)
			r.rp, r.cursor, r.cursorTS = engine.NewReplayer(), 0, time.Time{}
			return r, os.Remove(cachePath)
		}
		r.cursor, r.cursorTS = e.Seq, e.TS
		good += int64(len(line))
	}
	if st, err := f.Stat(); err == nil && st.Size() > good {
		r.log.Warn("replica cache has a torn tail; truncating", "bytes", st.Size()-good)
		if err := os.Truncate(cachePath, good); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// Cursor is the last applied event seq.
func (r *Replica) Cursor() uint64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.cursor
}

// Run follows the server's change feed until ctx ends.
func (r *Replica) Run(ctx context.Context) error {
	f, err := os.OpenFile(r.cache, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	backoff := time.Second
	for ctx.Err() == nil {
		r.mu.RLock()
		cur, curTS := r.cursor, r.cursorTS
		r.mu.RUnlock()
		ch, err := r.c.ChangesAt(ctx, &cur, curTS, 30*time.Second, 1000)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if client.Code(err) == model.CodeCursorReset {
				r.log.Warn("replica: server history no longer contains our cursor (restored from backup?); discarding the cache and resyncing", "cursor", cur, "err", err)
				if err := r.reset(f, w); err != nil {
					return err
				}
				continue
			}
			r.online.Store(false)
			r.log.Warn("replica: change feed error", "err", err, "retry_in", backoff)
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return nil
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		backoff = time.Second
		if err := r.apply(ch.Events, w); err != nil {
			return err
		}
		if err := w.Flush(); err != nil {
			return err
		}
		r.online.Store(true)
		r.syncedAt.Store(time.Now().UnixNano())
	}
	return nil
}

// reset drops all local state and truncates the cache so the next poll
// rebuilds from cursor 0.
func (r *Replica) reset(f *os.File, w *bufio.Writer) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.online.Store(false)
	w.Reset(f)
	if err := f.Truncate(0); err != nil {
		return err
	}
	r.rp, r.cursor, r.cursorTS = engine.NewReplayer(), 0, time.Time{}
	return nil
}

func (r *Replica) apply(evs []client.Event, w *bufio.Writer) error {
	if len(evs) == 0 {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ce := range evs {
		if ce.Seq <= r.cursor {
			continue
		}
		// The feed carries ids only; the replayer resolves them to numbers.
		e := model.Event{Seq: ce.Seq, TS: ce.TS, Actor: ce.Actor, Type: ce.Type, ID: ce.ID, Payload: ce.Data}
		if err := r.rp.Apply(e); err != nil {
			return fmt.Errorf("replica apply: %w (delete %s to resync)", err, r.cache)
		}
		b, _ := json.Marshal(e)
		w.Write(b)
		w.WriteByte('\n')
		r.cursor, r.cursorTS = e.Seq, e.TS
	}
	return nil
}

// Status describes replica freshness.
type Status struct {
	Cursor   uint64    `json:"cursor"`
	Online   bool      `json:"online"`
	SyncedAt time.Time `json:"synced_at"`
}

func (r *Replica) Status() Status {
	return Status{Cursor: r.Cursor(), Online: r.online.Load(), SyncedAt: time.Unix(0, r.syncedAt.Load())}
}

func (r *Replica) read(fn func(s *engine.State) (any, error)) (any, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return fn(r.rp.State())
}

// Handler serves the read-only subset of the API from local state.
func (r *Replica) Handler() http.Handler {
	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, v any, err error) {
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			me, ok := err.(*model.Error)
			if !ok {
				me = model.Errf(model.CodeInternal, "%v", err)
			}
			status := 400
			if me.Code == model.CodeNotFound {
				status = 404
			}
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(map[string]any{"error": me})
			return
		}
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		enc.Encode(v)
	}
	mux.HandleFunc("GET /replica/status", func(w http.ResponseWriter, _ *http.Request) { write(w, r.Status(), nil) })
	mux.HandleFunc("GET /v1/tickets", func(w http.ResponseWriter, req *http.Request) {
		q, text, err := engine.ParseQueryValues(req.URL.Query())
		if err == nil && text != "" {
			err = model.Invalid("full-text search is server-only")
		}
		if err != nil {
			write(w, nil, err)
			return
		}
		v, err := r.read(func(s *engine.State) (any, error) { return s.Run(q) })
		write(w, v, err)
	})
	mux.HandleFunc("GET /v1/tickets/{id}", func(w http.ResponseWriter, req *http.Request) {
		f, err := engine.ParseFields(req.URL.Query().Get("fields"))
		if err != nil {
			write(w, nil, err)
			return
		}
		v, err := r.read(func(s *engine.State) (any, error) {
			n, err := s.Resolve(req.PathValue("id"))
			if err != nil {
				return nil, err
			}
			v, err := s.Get(n, f)
			if err == nil && f&engine.FComments != 0 {
				for _, c := range r.rp.Comments {
					if c.N == n {
						v.Comments = append(v.Comments, c)
					}
				}
			}
			return v, err
		})
		write(w, v, err)
	})
	mux.HandleFunc("GET /v1/plan/{id}", func(w http.ResponseWriter, req *http.Request) {
		v, err := r.read(func(s *engine.State) (any, error) {
			n, err := s.Resolve(req.PathValue("id"))
			if err != nil {
				return nil, err
			}
			return s.Plan(n)
		})
		write(w, v, err)
	})
	mux.HandleFunc("GET /v1/vocabulary", func(w http.ResponseWriter, _ *http.Request) {
		v, err := r.read(func(s *engine.State) (any, error) {
			v := map[string]any{"projects": s.Projects(), "statuses": s.Statuses(), "labels": s.Labels(), "settings": s.Settings()}
			if ms := s.MemberNames(); len(ms) > 0 {
				v["members"] = ms // like the server's, omitted when empty
			}
			return v, nil
		})
		write(w, v, err)
	})
	// Like the server, refuse a query string that r.URL.Query() would
	// partly drop, rather than answer a wider read (T-51).
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if _, err := url.ParseQuery(req.URL.RawQuery); err != nil {
			write(w, nil, model.Invalid("malformed query: %v", err))
			return
		}
		mux.ServeHTTP(w, req)
	})
}

// Serve listens on a unix socket until ctx ends.
func (r *Replica) Serve(ctx context.Context, socket string) error {
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		return err
	}
	_ = os.Remove(socket)
	ln, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	defer os.Remove(socket)
	srv := &http.Server{Handler: r.Handler(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// LocalClient returns a client that talks to a running replica's socket,
// or nil if none is running and fresh (synced within maxAge).
func LocalClient(socket string, maxAge time.Duration) *client.Client {
	if _, err := os.Stat(socket); err != nil {
		return nil
	}
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}}
	c := &client.Client{BaseURL: "http://replica", HTTP: &http.Client{Transport: tr, Timeout: 2 * time.Second}}
	var st Status
	if err := c.Do(context.Background(), "GET", "/replica/status", nil, &st); err != nil {
		return nil
	}
	if !st.Online || time.Since(st.SyncedAt) > maxAge {
		return nil
	}
	return c
}
