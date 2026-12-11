package main

// Local mode: a board in .cutie/ next to the repo, served by one `qt serve --db`
// daemon per database on a Unix socket next to it. Every qt process and
// every `qt mcp` session talks to that daemon, so the single-writer rule
// holds across processes: the engine, the API and the watch hub are the
// same as on a server.
//
// Files in .cutie/: db (with db-wal and db-shm), db.sock (the socket, 0600),
// db.lock (an flock elects the daemon; it also holds the daemon's pid and
// version, for people), db.log (the daemon's log), blobs/ (attachment
// bytes, see internal/blob).

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/blob"
	"github.com/cutie-hq/cutie/internal/client"
	"github.com/cutie-hq/cutie/internal/hooks"
	"github.com/cutie-hq/cutie/internal/mcp"
	"github.com/cutie-hq/cutie/internal/tenant"
)

// localWorkspace is the workspace id of every local board.
const localWorkspace = "local"

// boardDir is the directory that holds a local board's files, and dbName
// the db's name in it.
const (
	boardDir = ".cutie"
	dbName   = "db"
)

// boardDB is the db of the board kept in dir: dir/.cutie/db.
func boardDB(dir string) string { return filepath.Join(dir, boardDir, dbName) }

// blobDir is where db's daemon keeps attachment bytes: blobs/ beside a
// .cutie/db, or <db>.blobs for a db with any other name (--db, CUTIE_DB), so two
// boards in one directory never share a blob store.
func blobDir(db string) string {
	if filepath.Base(db) == dbName {
		return filepath.Join(filepath.Dir(db), "blobs")
	}
	return db + ".blobs"
}

// defaultIdleExit is how long a daemon waits with nothing to do before it
// exits (env CUTIE_DAEMON_IDLE).
const defaultIdleExit = 15 * time.Minute

// sockPath is the daemon's socket for db: next to it, or, when that path is
// too long for a Unix socket (about 104 bytes), in a per-user dir under a
// name derived from db.
func sockPath(db string) string {
	if p := db + ".sock"; len(p) < 100 {
		return p
	}
	dir := filepath.Join(sockBase(), fmt.Sprintf("cutie-%d", os.Getuid()))
	_ = os.MkdirAll(dir, 0o700)
	h := sha256.Sum256([]byte(db))
	return filepath.Join(dir, hex.EncodeToString(h[:8])+".sock")
}

// sockFits refuses a socket path too long for a Unix socket (sun_path less
// its NUL: 107 bytes on Linux, 103 on macOS), which bind and dial would
// only report as "invalid argument" (T-161). Only a long-path board with no
// runtime dir of the user's own and a long HOME gets there.
func sockFits(sock string) error {
	if max := len(syscall.RawSockaddrUnix{}.Path) - 1; len(sock) > max {
		return fmt.Errorf("socket path %s is %d bytes, too long for a Unix socket (max %d): shorten HOME, give the user a 0700 /run/user/%d of their own, or move the repo to a shorter path", sock, len(sock), max, os.Getuid())
	}
	return nil
}

// sockBase is where a long path's socket dir goes (a var: tests move it).
var sockBase = defaultSockBase

// defaultSockBase is the user's runtime dir, /run/user/<uid>, when it is
// there and private to them, else ~/.cache: the same answer in every
// process of the user's, whatever its environment. XDG_RUNTIME_DIR is not
// read: a harness that starts qt mcp without it (Codex) would otherwise
// compute a different socket than the shell's qt and miss its daemon
// (T-158). Never the shared temp dir while the user has a home: another
// user could create cutie-<uid> there first and swap in their own socket.
func defaultSockBase() string {
	run := fmt.Sprintf("/run/user/%d", os.Getuid())
	if fi, err := os.Stat(run); err == nil && fi.IsDir() && fi.Mode().Perm()&0o077 == 0 {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Uid == uint32(os.Getuid()) {
			return run
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".cache")
	}
	return os.TempDir()
}

// canonDB is db as an absolute path with symlinks resolved in its deepest
// existing directory (qt init names a .cutie/ that doesn't exist yet), so
// every process names one board (and its socket) the same.
func canonDB(db string) (string, error) {
	abs, err := filepath.Abs(db)
	if err != nil {
		return "", err
	}
	for dir, rest := filepath.Dir(abs), filepath.Base(abs); ; {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(real, rest), nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return abs, nil
		}
		dir, rest = parent, filepath.Join(filepath.Base(dir), rest)
	}
}

// daemonInfo is GET /local/info.
type daemonInfo struct {
	Version string    `json:"version"`
	PID     int       `json:"pid"`
	DB      string    `json:"db"`
	Started time.Time `json:"started"`
}

// probe is a short-lived client for the daemon's own endpoints.
func probe(sock string) *http.Client {
	return &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		},
	}}
}

// errBoardGone is a daemon whose board was deleted or replaced: it is
// exiting, and the next daemon serves the new board.
var errBoardGone = errors.New("the daemon's board was deleted or replaced")

// getInfo asks the daemon on sock who it is.
func getInfo(sock string) (*daemonInfo, error) {
	res, err := probe(sock).Get("http://qt/local/info")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var info daemonInfo
	if res.StatusCode == http.StatusGone {
		return nil, errBoardGone
	}
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("%s answered /local/info with %s", sock, res.Status)
	}
	return &info, json.NewDecoder(res.Body).Decode(&info)
}

// dialFailed reports an error from reaching a socket nothing serves.
func dialFailed(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

// ensureDaemon makes sure a daemon serves db, starting one if none does.
// With replace, a daemon of another qt version is stopped and replaced; the
// MCP bridge passes false and uses whatever runs. With create, the daemon
// may create db (qt init).
func ensureDaemon(db string, replace, create bool) error {
	sock := sockPath(db)
	if err := sockFits(sock); err != nil {
		return err
	}
	deadline := time.Now().Add(15 * time.Second)
	var child <-chan error
	for {
		info, err := getInfo(sock)
		switch {
		case err == nil && (!replace || info.Version == version):
			return nil
		case err == nil:
			// Another qt version: stop it, then start ours.
			if res, err := probe(sock).Post("http://qt/local/shutdown", "", nil); err == nil {
				res.Body.Close()
			}
			for time.Now().Before(deadline) {
				if _, err := getInfo(sock); err != nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			child = nil
			continue
		case errors.Is(err, errBoardGone):
			// It serves a deleted board and is exiting: wait until it has
			// left the socket, then start ours.
			for time.Now().Before(deadline) {
				if _, err := getInfo(sock); !errors.Is(err, errBoardGone) {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			child = nil
			continue
		case !dialFailed(err):
			return fmt.Errorf("the qt daemon for %s: %w", db, err)
		}
		if child == nil {
			if !create && !isFile(db) { // deleted under a running qt mcp
				return fmt.Errorf("no board at %s: run qt init", db)
			}
			if child, err = spawnDaemon(db, create); err != nil {
				return err
			}
		}
		select {
		case err := <-child:
			if err != nil {
				return daemonFailed(db, err)
			}
			child = nil // it lost the election: another daemon answers next
		case <-time.After(10 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the qt daemon for %s didn't answer in time (log: %s)", db, db+".log")
		}
	}
}

// spawnDaemon starts `qt serve --db` detached from this process: its own
// session, stdin from /dev/null, output to the log. The channel gets its
// exit.
func spawnDaemon(db string, create bool) (<-chan error, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	logPath := db + ".log"
	if fi, err := os.Stat(logPath); err == nil && fi.Size() > 1<<20 {
		_ = os.Truncate(logPath, 0)
	}
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("starting the qt daemon: %w", err)
	}
	defer logf.Close()
	args := []string{"serve", "--db", db}
	if create {
		args = append(args, "--create")
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(db)
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting the qt daemon: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	return done, nil
}

// daemonFailed reports a daemon that exited with an error, quoting the
// error it logged.
func daemonFailed(db string, err error) error {
	b, _ := os.ReadFile(db + ".log")
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if msg, ok := strings.CutPrefix(lines[i], "Error: "); ok {
			return errors.New(msg)
		}
	}
	return fmt.Errorf("the qt daemon for %s exited (%v); see %s", db, err, db+".log")
}

// localClient talks to db's daemon as actor as; a failed dial starts the
// daemon again (it may have exited while idle).
func localClient(db, as string) *client.Client {
	c := client.NewUnix(sockPath(db), func() error { return ensureDaemon(db, false, false) })
	c.Header = http.Header{api.AsHeader: {as}}
	return c
}

// errLostElection ends a daemon that found another one serving the board.
var errLostElection = errors.New("another daemon serves this board")

// serveLocal is `qt serve --db`: the daemon for one local board. It never
// opens a TCP listener.
func serveLocal(ctx context.Context, db string, create bool, idle time.Duration) error {
	db, err := canonDB(db)
	if err != nil {
		return err
	}
	syscall.Umask(0o077) // the db, its WAL and the socket: owner only
	if !create {
		if _, err := os.Stat(db); err != nil {
			return fmt.Errorf("no board at %s: run qt init", db)
		}
	}
	sock := sockPath(db)
	if err := sockFits(sock); err != nil {
		return err
	}
	lock, err := takeLock(db+".lock", sock)
	if errors.Is(err, errLostElection) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Close() // releases the flock: the next daemon may start

	// The lock is ours, so a socket file left behind is stale.
	if _, err := os.Lstat(sock); err == nil {
		if _, err := getInfo(sock); err == nil {
			return nil
		}
		_ = os.Remove(sock)
	}
	started := time.Now().UTC()
	_ = lock.Truncate(0)
	stamp, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "version": version, "socket": sock})
	_, _ = lock.WriteAt(append(stamp, '\n'), 0)

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	// The membership and avatar backfills run when the board loads.
	svc := &api.Service{}
	// Outbound webhooks deliver from the daemon too. A local board is the
	// user's own machine, so private addresses (a receiver on localhost)
	// are allowed.
	hk := hooks.New(hooks.Options{AllowPrivate: true, Version: version, Logger: log})
	onLoad := func(ctx context.Context, h *tenant.Handle) error {
		err := errors.Join(svc.ReconcileMembers(ctx, h), svc.BackfillAvatars(ctx, h))
		hk.Opened(ctx, h)
		return err
	}
	reg, err := tenant.NewRegistry(filepath.Dir(db), tenant.Options{Logger: log, OnLoad: onLoad, Path: func(id string) string {
		if id == localWorkspace {
			return db
		}
		return ""
	}})
	if err != nil {
		return err
	}
	defer reg.Close()
	hk.Bind(reg)
	svc.Hooks = hk
	defer hk.Close() // before reg.Close: flushes hook cursors
	// Open now: migrations run here, once per daemon start, under the lock.
	if _, err := reg.Get(ctx, localWorkspace); err != nil {
		return err
	}
	// The file this daemon serves: when db is deleted (rm -rf .cutie) or
	// replaced (a new qt init), the daemon exits, so the next client starts
	// one for the board now at db.
	served, err := os.Stat(db)
	if err != nil {
		return err
	}
	gone := func() bool {
		fi, err := os.Stat(db)
		if err != nil {
			return errors.Is(err, os.ErrNotExist)
		}
		return !os.SameFile(served, fi)
	}

	blobs, err := blob.NewFS(blobDir(db))
	if err != nil {
		return err
	}
	svc.Reg, svc.Blobs = reg, blobs
	mcp.Version = version
	srv := &api.Server{Svc: svc, Log: log, MCP: mcp.Handler(svc, log), Version: version}
	stop := make(chan struct{})
	var stopOnce sync.Once
	mux := http.NewServeMux()
	mux.HandleFunc("GET /local/info", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(daemonInfo{Version: version, PID: os.Getpid(), DB: db, Started: started})
	})
	mux.HandleFunc("POST /local/shutdown", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		stopOnce.Do(func() { close(stop) })
	})
	mux.Handle("/", srv.LocalHandler(localWorkspace, fallbackActor()))
	act := &activity{last: time.Now()}
	inner := act.wrap(mux)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gone() {
			stopOnce.Do(func() { close(stop) })
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusGone)
			io.WriteString(w, `{"error":{"code":"board_gone","message":"this daemon's board was deleted or replaced","hint":"run the command again"}}`+"\n")
			return
		}
		inner.ServeHTTP(w, r)
	})

	ln, err := net.Listen("unix", sock)
	if err != nil {
		return err
	}
	// Remove the socket at exit only while it is still ours: once the board
	// is gone, the next daemon may have bound the same path.
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	ours, err := os.Lstat(sock)
	if err != nil {
		ln.Close()
		return err
	}
	defer func() {
		if fi, err := os.Lstat(sock); err == nil && os.SameFile(ours, fi) {
			_ = os.Remove(sock)
		}
	}()
	base, cancelBase := context.WithCancel(context.Background())
	defer cancelBase()
	hs := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context { return base }}
	hs.RegisterOnShutdown(func() { time.AfterFunc(time.Second, cancelBase) })
	errc := make(chan error, 1)
	go func() { errc <- hs.Serve(ln) }()
	log.Info("daemon ready", "db", db, "socket", sock, "version", version, "pid", os.Getpid())

	sig, stopSig := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSig()
	// At least every 2 s, so a daemon whose board is gone exits soon.
	tick := time.NewTicker(min(max(idle/4, 10*time.Millisecond), 2*time.Second))
	defer tick.Stop()
	why := ""
wait:
	for {
		select {
		case <-sig.Done():
			why = "signal"
			break wait
		case <-stop:
			why = "asked to stop"
			break wait
		case err := <-errc:
			log.Error("listener failed", "err", err)
			why = "listener failed"
			break wait
		case <-tick.C:
			if gone() {
				why = "board gone"
				break wait
			}
			if act.idleFor() >= idle && !watched(reg) {
				why = "idle"
				break wait
			}
		}
	}
	log.Info("daemon stopping", "why", why)
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = hs.Shutdown(sctx) // closes the listener; the deferred check removes the socket
	return nil
}

// takeLock elects this process as the board's daemon: an exclusive flock
// on the lock file. When another process holds it, wait while it starts or
// stops; if it answers on the socket, it is the daemon (errLostElection).
func takeLock(path, sock string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			f.Close()
			return nil, err
		}
		if _, err := getInfo(sock); err == nil {
			f.Close()
			return nil, errLostElection
		}
		if time.Now().After(deadline) {
			b, _ := io.ReadAll(io.LimitReader(f, 512))
			f.Close()
			return nil, fmt.Errorf("%s is held (%s) but nothing answers on %s", path, bytes.TrimSpace(b), sock)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// lockFree reports that no daemon holds db's lock.
func lockFree(db string) bool {
	f, err := os.OpenFile(db+".lock", os.O_RDWR, 0)
	if err != nil {
		return true
	}
	defer f.Close()
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return false
	}
	syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return true
}

// fallbackActor names requests that carry no X-Cutie-As: the daemon's user.
func fallbackActor() string {
	if u := strings.ToLower(os.Getenv("USER")); u != "" {
		return u
	}
	return localWorkspace
}

// activity tracks requests in flight and when the last one ended, for the
// idle exit. A watch stream or a long poll is in flight while it lasts.
type activity struct {
	mu       sync.Mutex
	inflight int
	last     time.Time
}

func (a *activity) wrap(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.inflight++
		a.mu.Unlock()
		defer func() {
			a.mu.Lock()
			a.inflight--
			a.last = time.Now()
			a.mu.Unlock()
		}()
		h.ServeHTTP(w, r)
	})
}

// watched reports whether anything holds a workspace open: a webhook
// with a backlog or retrying holds its hub (T-101), so the daemon stays up
// to deliver it.
func watched(reg *tenant.Registry) bool {
	n := int64(0)
	reg.ForEach(func(h *tenant.Handle) { n += h.Hub.Watchers() })
	return n > 0
}

func (a *activity) idleFor() time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.inflight > 0 {
		return 0
	}
	return time.Since(a.last)
}
