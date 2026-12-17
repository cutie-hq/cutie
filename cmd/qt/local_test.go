package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/cutie-hq/cutie/internal/hooks"
)

// localEnv isolates qt from the user's config and environment, and makes
// stray daemons exit soon.
func localEnv(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, k := range []string{"CUTIE_URL", "CUTIE_TOKEN", "CUTIE_DB", "CUTIE_AS", "CUTIE_TEST_VERSION", "CUTIE_TEST_SOCK_DIR"} {
		t.Setenv(k, "")
	}
	t.Setenv("CUTIE_DAEMON_IDLE", "1m")
}

// initBoard runs qt init in a new repo and returns the repo and its db; the
// daemon is stopped when the test ends.
func initBoard(t *testing.T) (repo, db string) {
	t.Helper()
	localEnv(t)
	repo = newRepo(t, "")
	r := qtIn(t, repo, nil, "", "init", "--yes").ok(t, "init")
	db = boardDB(repo)
	t.Cleanup(func() { stopDaemon(db) })
	if !strings.HasPrefix(r.out, "Created "+db+" (project Main, tickets T-1, T-2, ...)\nAdded .cutie/ to ") {
		t.Fatalf("init: %q", r.out)
	}
	return repo, db
}

// lockHeld reports whether a daemon holds db's lock.
func lockHeld(t *testing.T, db string) bool { return !lockFree(db) }

// qt init creates the board once and ignores it in git; with no daemon
// running, concurrent qt processes elect one daemon and claim_next hands
// each ticket to exactly one of them.
func TestLocalConcurrentClaims(t *testing.T) {
	repo, db := initBoard(t)
	if b, _ := os.ReadFile(filepath.Join(repo, ".gitignore")); string(b) != ".cutie/\n" {
		t.Fatalf(".gitignore: %q", b)
	}
	if r := qtIn(t, repo, nil, "", "init", "--yes").ok(t, "init again"); r.out != db+" already exists\n" {
		t.Fatalf("init again: %q", r.out)
	}
	if out := git(t, repo, "status", "--porcelain"); out != "?? .gitignore" {
		t.Fatalf("git sees the board: %q", out)
	}
	for i := 0; i < 3; i++ {
		qtIn(t, repo, nil, "", "new", fmt.Sprintf("t%d", i)).ok(t, "new")
	}
	stopDaemon(db)
	if lockHeld(t, db) {
		t.Fatal("daemon still running")
	}
	readyLines := func() int {
		b, _ := os.ReadFile(db + ".log")
		return strings.Count(string(b), `msg="daemon ready"`)
	}
	before := readyLines()

	const n = 8
	results := make([]result, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = qtIn(t, repo, nil, "", "claim", "--json", "--as", fmt.Sprintf("agent-%d", i))
		}()
	}
	wg.Wait()
	var won []string
	for i, r := range results {
		r.ok(t, fmt.Sprintf("claim %d", i))
		var out struct {
			Ticket *struct {
				ID    string `json:"id"`
				Lease struct {
					Holder string `json:"holder"`
				} `json:"lease"`
			} `json:"ticket"`
		}
		if err := json.Unmarshal([]byte(r.out), &out); err != nil {
			t.Fatalf("claim %d: %v %q", i, err, r.out)
		}
		if out.Ticket != nil {
			if out.Ticket.Lease.Holder != fmt.Sprintf("agent-%d", i) {
				t.Fatalf("claim %d leased to %s", i, out.Ticket.Lease.Holder)
			}
			won = append(won, out.Ticket.ID)
		}
	}
	sort.Strings(won)
	if strings.Join(won, ",") != "T-1,T-2,T-3" {
		t.Fatalf("winners: %v", won)
	}
	if n := readyLines() - before; n != 1 {
		t.Fatalf("%d daemons started for 8 racing processes, want 1", n)
	}
	info, err := getInfo(sockPath(db))
	if err != nil {
		t.Fatal(err)
	}
	lock, _ := os.ReadFile(db + ".lock")
	if !strings.Contains(string(lock), fmt.Sprintf(`"pid":%d`, info.PID)) {
		t.Fatalf("lock %s, daemon pid %d", lock, info.PID)
	}

	// Claiming one id from several processes: exactly one gets it.
	qtIn(t, repo, nil, "", "new", "contended").ok(t, "new")
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = qtIn(t, repo, nil, "", "claim", "T-4", "--json", "--as", fmt.Sprintf("b-%d", i))
		}()
	}
	wg.Wait()
	okCount, held := 0, 0
	for _, r := range results[:4] {
		r.ok(t, "claim T-4")
		switch {
		case strings.Contains(r.out, `"tickets"`):
			okCount++
		case strings.Contains(r.out, `"why"`):
			held++
		default:
			t.Fatalf("claim T-4: %+v", r)
		}
	}
	if okCount != 1 || held != 3 {
		t.Fatalf("claim T-4: %d ok, %d refused", okCount, held)
	}
	if r := qtIn(t, repo, nil, "", "admin", "verify").ok(t, "verify"); !strings.HasPrefix(r.out, "ok: 4 tickets") {
		t.Fatalf("verify: %q", r.out)
	}
}

// A linked worktree uses the main checkout's board; --global and CUTIE_DB
// override discovery.
func TestLocalResolution(t *testing.T) {
	repo, db := initBoard(t)
	wt := filepath.Join(filepath.Dir(repo), "wt")
	git(t, repo, "worktree", "add", "-q", "-b", "t-1-x", wt)
	r := qtIn(t, wt, nil, "", "config", "show").ok(t, "show in worktree")
	if !strings.Contains(r.out, "board    "+db+"\n") || !strings.Contains(r.out, "via      the main checkout's board") {
		t.Fatalf("worktree: %s", r.out)
	}
	qtIn(t, wt, nil, "", "new", "from the worktree").ok(t, "new")
	if r := qtIn(t, repo, nil, "", "get", "T-1", "-f", "title").ok(t, "get"); !strings.Contains(r.out, "from the worktree") {
		t.Fatalf("same board: %s", r.out)
	}

	// --global: the login, even here.
	srvURL, tok := hostedEnv(t)
	qtIn(t, repo, nil, tok, "auth", "login", "--url", srvURL, "--token-stdin").ok(t, "login")
	if r := qtIn(t, repo, nil, "", "--global", "ls").ok(t, "--global ls"); strings.Contains(r.out, "from the worktree") {
		t.Fatalf("--global: %s", r.out)
	}
	qtIn(t, repo, nil, "", "comment", "T-1", "hi", "--as", "impl-1").ok(t, "comment --as")
	if r := qtIn(t, repo, nil, "", "get", "T-1", "-f", "comments").ok(t, "get"); !strings.Contains(r.out, "\n#1 impl-1 ") {
		t.Fatalf("local wins over the login: %s", r.out)
	}
	qtIn(t, repo, nil, "from stdin\n", "comment", "T-1", "--body-file", "-", "--as", "impl-1").ok(t, "comment --body-file - --as")
	if r := qtIn(t, repo, nil, "", "get", "T-1", "-f", "comments").ok(t, "get"); !strings.Contains(r.out, "\n#2 impl-1 ") || !strings.Contains(r.out, "\n  from stdin\n") {
		t.Fatalf("comment --body-file - --as: %s", r.out)
	}
	if r := qtIn(t, repo, nil, "", "--global", "ls", "--as", "x"); r.code == 0 || !strings.Contains(r.err, "--as works only on a local board") {
		t.Fatalf("--as on a server: %+v", r)
	}
	if r := qtIn(t, repo, []string{"CUTIE_AS=Bad Name"}, "", "ls"); r.code == 0 || !strings.Contains(r.err, `actor "Bad Name"`) {
		t.Fatalf("bad actor: %+v", r)
	}

	// CUTIE_DB names another board; with CUTIE_URL too it is ambiguous.
	other := newRepo(t, "")
	qtIn(t, other, nil, "", "init", "--yes", "--prefix", "OPS").ok(t, "init other")
	otherDB := boardDB(other)
	t.Cleanup(func() { stopDaemon(otherDB) })
	if r := qtIn(t, repo, []string{"CUTIE_DB=" + otherDB}, "", "new", "x").ok(t, "CUTIE_DB new"); r.out != "created OPS-1\n" {
		t.Fatalf("CUTIE_DB: %s", r.out)
	}
	if r := qtIn(t, repo, []string{"CUTIE_DB=" + otherDB, "CUTIE_URL=" + srvURL}, "", "ls"); r.code == 0 || !strings.Contains(r.err, "unset one") {
		t.Fatalf("CUTIE_DB and CUTIE_URL: %+v", r)
	}
	// Outside any board and logged out: say how to get one.
	qtIn(t, repo, nil, "", "auth", "logout").ok(t, "logout")
	if r := qtIn(t, t.TempDir(), nil, "", "ls"); r.code == 0 || !strings.Contains(r.err, "run qt init") {
		t.Fatalf("no board: %+v", r)
	}
}

// The daemon replaces a stale socket and lock, is replaced by a CLI of
// another version, exits when idle, and refuses a newer schema.
func TestLocalDaemonLifecycle(t *testing.T) {
	repo, db := initBoard(t)
	sock := sockPath(db)
	stopDaemon(db)

	// A socket nothing serves and a lock file with someone else's stamp.
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	ln.Close()
	os.WriteFile(db+".lock", []byte(`{"pid":1,"version":"old"}`), 0o600)
	qtIn(t, repo, nil, "", "ls").ok(t, "ls over a stale socket")
	// The daemon opens its blob store in .cutie/, inside the .cutie/ ignore.
	if fi, err := os.Stat(filepath.Join(repo, ".cutie", "blobs")); err != nil || !fi.IsDir() {
		t.Fatalf(".cutie/blobs: %v", err)
	}
	if err := exec.Command("git", "-C", repo, "check-ignore", "-q", ".cutie/blobs").Run(); err != nil {
		t.Fatalf(".cutie/blobs is not ignored: %v", err)
	}

	// Another version replaces it.
	old, _ := getInfo(sock)
	qtIn(t, repo, []string{"CUTIE_TEST_VERSION=v2"}, "", "ls").ok(t, "ls as v2")
	info, err := getInfo(sock)
	if err != nil || info.Version != "v2" || info.PID == old.PID {
		t.Fatalf("after v2: %+v %v (was %+v)", info, err, old)
	}
	// The same version reuses it.
	qtIn(t, repo, []string{"CUTIE_TEST_VERSION=v2"}, "", "ls").ok(t, "ls as v2 again")
	if again, _ := getInfo(sock); again == nil || again.PID != info.PID {
		t.Fatalf("v2 again: %+v", again)
	}

	// Idle exit.
	stopDaemon(db)
	qtIn(t, repo, []string{"CUTIE_DAEMON_IDLE=300ms"}, "", "ls").ok(t, "ls")
	deadline := time.Now().Add(10 * time.Second)
	for lockHeld(t, db) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if lockHeld(t, db) {
		t.Fatal("the daemon didn't exit when idle")
	}
	if _, err := os.Lstat(sock); !os.IsNotExist(err) {
		t.Fatalf("socket left behind: %v", err)
	}

	// A board a newer qt migrated.
	sdb, err := sql.Open("sqlite3", db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sdb.Exec(`PRAGMA user_version = 9999`); err != nil {
		t.Fatal(err)
	}
	sdb.Close()
	if r := qtIn(t, repo, nil, "", "ls"); r.code == 0 || !strings.Contains(r.err, "newer than this qt") || !strings.Contains(r.err, "upgrade qt") {
		t.Fatalf("newer schema: %+v", r)
	}
}

// A board whose .cutie/db.sock is too long for a Unix socket puts the socket
// in the per-user runtime dir instead; the daemon starts, serves, verifies
// and exits when idle there as it does beside the db.
func TestLocalLongPathSocket(t *testing.T) {
	localEnv(t)
	run := t.TempDir()
	t.Setenv("CUTIE_TEST_SOCK_DIR", run)
	repo := longRepo(t)
	db := boardDB(repo)
	sock := sockPath(db)
	if want := filepath.Join(run, fmt.Sprintf("cutie-%d", os.Getuid())); filepath.Dir(sock) != want {
		t.Fatalf("socket %s, want it in %s", sock, want)
	}
	qtIn(t, repo, []string{"CUTIE_DAEMON_IDLE=300ms"}, "", "init", "--yes").ok(t, "init")
	t.Cleanup(func() { stopDaemon(db) })
	qtIn(t, repo, []string{"CUTIE_DAEMON_IDLE=300ms"}, "", "new", "far away").ok(t, "new")
	if info, err := getInfo(sock); err != nil || info.DB != db {
		t.Fatalf("daemon on %s: %+v %v", sock, info, err)
	}
	if _, err := os.Lstat(db + ".sock"); !os.IsNotExist(err) {
		t.Fatalf("a socket beside the db: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for lockHeld(t, db) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if lockHeld(t, db) {
		t.Fatal("the daemon didn't exit when idle")
	}
	if _, err := os.Lstat(sock); !os.IsNotExist(err) {
		t.Fatalf("socket left behind: %v", err)
	}
	qtIn(t, repo, nil, "", "admin", "verify").ok(t, "verify")
	if r := qtIn(t, repo, nil, "", "ls").ok(t, "ls after idle exit"); !strings.Contains(r.out, "far away") {
		t.Fatalf("respawn: %s", r.out)
	}
}

// T-158: a long path's socket doesn't depend on the environment, so a qt
// started without XDG_RUNTIME_DIR (Codex's qt mcp) reaches the daemon a
// shell's qt started, and the reverse: one daemon serves both.
func TestLocalLongPathSocketAcrossEnvs(t *testing.T) {
	for _, first := range []string{"set", "unset"} {
		t.Run("first="+first, func(t *testing.T) {
			localEnv(t) // CUTIE_TEST_SOCK_DIR empty: the real socket dir
			set, unset := "XDG_RUNTIME_DIR="+t.TempDir(), "XDG_RUNTIME_DIR="
			a, b := set, unset
			if first == "unset" {
				a, b = unset, set
			}
			repo := longRepo(t)
			db := boardDB(repo)
			t.Cleanup(func() { stopDaemon(db) })
			qtIn(t, repo, []string{a}, "", "init", "--yes").ok(t, "init")
			before, err := getInfo(sockPath(db))
			if err != nil {
				t.Fatal(err)
			}
			qtIn(t, repo, []string{b}, "", "new", "from the other env").ok(t, "new")
			if r := qtIn(t, repo, []string{a}, "", "ls").ok(t, "ls"); !strings.Contains(r.out, "from the other env") {
				t.Fatalf("ls: %s", r.out)
			}
			if after, err := getInfo(sockPath(db)); err != nil || after.PID != before.PID {
				t.Fatalf("daemon after both envs: %+v %v, want pid %d", after, err, before.PID)
			}
		})
	}
}

// longRepo is a new git repo whose .cutie/db.sock is too long for a Unix
// socket, so its daemon's socket goes in the runtime dir.
func longRepo(t *testing.T) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), strings.Repeat("long-path-", 10))
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	repo, _ = filepath.EvalSymlinks(repo)
	git(t, repo, "init", "-q")
	if db := boardDB(repo); len(db+".sock") < 100 {
		t.Fatalf("path too short to test the fallback: %s", db)
	}
	return repo
}

// waitExit waits a few seconds for process pid to exit.
func waitExit(t *testing.T, pid int, what string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		if syscall.Kill(pid, 0) == syscall.ESRCH {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s: daemon %d still running", what, pid)
}

// T-105: rm -rf .cutie then qt init makes a fresh board instead of reaching
// the old daemon (a long path's socket in the runtime dir survives the rm),
// and the old daemon's exit leaves the new daemon's socket alone (a short
// path's new .cutie/db.sock is bound while the old daemon still runs).
func TestLocalReinit(t *testing.T) {
	for _, long := range []bool{false, true} {
		t.Run(fmt.Sprintf("long=%v", long), func(t *testing.T) {
			localEnv(t)
			t.Setenv("CUTIE_TEST_SOCK_DIR", t.TempDir())
			repo := newRepo(t, "")
			if long {
				repo = longRepo(t)
			}
			db := boardDB(repo)
			sock := sockPath(db)
			t.Cleanup(func() { stopDaemon(db) })
			qtIn(t, repo, nil, "", "init", "--yes").ok(t, "init")
			qtIn(t, repo, nil, "", "new", "first").ok(t, "new")
			old, err := getInfo(sock)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(filepath.Join(repo, boardDir)); err != nil {
				t.Fatal(err)
			}
			qtIn(t, repo, nil, "", "init", "--yes").ok(t, "init again")
			if r := qtIn(t, repo, nil, "", "ls").ok(t, "ls"); strings.Contains(r.out, "first") {
				t.Fatalf("ls shows the deleted board: %s", r.out)
			}
			cur, err := getInfo(sock)
			if err != nil || cur.PID == old.PID {
				t.Fatalf("daemon after re-init: %+v %v (was %d)", cur, err, old.PID)
			}
			waitExit(t, old.PID, "old daemon")
			if info, err := getInfo(sock); err != nil || info.PID != cur.PID {
				t.Fatalf("after the old daemon exited: %+v %v, want pid %d on %s", info, err, cur.PID, sock)
			}
		})
	}
}

// T-105: a daemon whose board is deleted exits within a tick (at most 2 s)
// though its idle exit is a minute away, answers a connection with
// errBoardGone, and removes its socket.
func TestLocalDaemonExitsWhenBoardGone(t *testing.T) {
	for _, long := range []bool{false, true} {
		t.Run(fmt.Sprintf("long=%v", long), func(t *testing.T) {
			localEnv(t)
			t.Setenv("CUTIE_TEST_SOCK_DIR", t.TempDir())
			repo := newRepo(t, "")
			if long {
				repo = longRepo(t)
			}
			db := boardDB(repo)
			sock := sockPath(db)
			t.Cleanup(func() { stopDaemon(db) })
			qtIn(t, repo, nil, "", "init", "--yes").ok(t, "init")
			info, err := getInfo(sock)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(filepath.Join(repo, boardDir)); err != nil {
				t.Fatal(err)
			}
			if long {
				// Its socket survives in the runtime dir: the next
				// connection hears that the board is gone.
				if _, err := getInfo(sock); !errors.Is(err, errBoardGone) {
					t.Fatalf("getInfo after rm: %v", err)
				}
			}
			waitExit(t, info.PID, "after rm -rf .cutie")
			if _, err := os.Lstat(sock); !os.IsNotExist(err) {
				t.Fatalf("socket left behind: %v", err)
			}
		})
	}
}

// T-105, T-98: a qt init that fails, whether creating the project or
// starting the daemon, leaves no .cutie/ behind, so a retry starts over
// instead of finding a half-made board.
func TestLocalFailedInitCleansUp(t *testing.T) {
	localEnv(t)
	repo := newRepo(t, "")
	if r := qtIn(t, repo, nil, "", "init", "--yes", "--prefix", "bad prefix"); r.code == 0 || !strings.Contains(r.err, "creating project") {
		t.Fatalf("init with a bad prefix: %+v", r)
	}
	if _, err := os.Lstat(filepath.Join(repo, boardDir)); !os.IsNotExist(err) {
		t.Fatalf(".cutie/ left behind after a failed project: %v", err)
	}

	// The socket fits nowhere: its runtime-dir path is too long too, so qt
	// says so before binding (T-161).
	t.Setenv("CUTIE_TEST_SOCK_DIR", filepath.Join(t.TempDir(), strings.Repeat("r", 120)))
	long := longRepo(t)
	for _, try := range []string{"init", "init again"} {
		r := qtIn(t, long, nil, "", "init", "--yes")
		if r.code == 0 || !strings.Contains(r.err, "too long for a Unix socket") || !strings.Contains(r.err, sockPath(boardDB(long))) || strings.Contains(r.err, "bind") {
			t.Fatalf("%s: %+v", try, r)
		}
		if _, err := os.Lstat(filepath.Join(long, boardDir)); !os.IsNotExist(err) {
			t.Fatalf("%s: .cutie/ left behind after a daemon failure: %v", try, err)
		}
	}
}

// T-105: a .cutie/ with a board's files but no db is an error, not a silent
// fallback to the login; an empty .cutie/, or one holding only other things
// (make run's .cutie/run), is no board, and --global still reaches the login.
func TestLocalHalfBoard(t *testing.T) {
	localEnv(t)
	srvURL, tok := hostedEnv(t)
	repo := newRepo(t, "")
	qtIn(t, repo, nil, tok, "auth", "login", "--url", srvURL, "--token-stdin").ok(t, "login")
	qt := filepath.Join(repo, boardDir)

	if err := os.Mkdir(qt, 0o755); err != nil {
		t.Fatal(err)
	}
	qtIn(t, repo, nil, "", "ls").ok(t, "ls with an empty .cutie/")
	if err := os.Mkdir(filepath.Join(qt, "run"), 0o755); err != nil {
		t.Fatal(err)
	}
	qtIn(t, repo, nil, "", "ls").ok(t, "ls with only .cutie/run")

	if err := os.WriteFile(filepath.Join(qt, "db.log"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if r := qtIn(t, repo, nil, "", "ls"); r.code == 0 || !strings.Contains(r.err, "no board in "+qt) || !strings.Contains(r.err, "run qt init, or remove") {
		t.Fatalf("half board: %+v", r)
	}
	qtIn(t, repo, nil, "", "--global", "ls").ok(t, "--global ls")
}

// canonDB resolves a symlinked board dir before qt init has made .cutie/, so
// the CLI and the daemon (which canonicalizes once .cutie/ exists) agree on
// the db, and on the socket hashed from it.
func TestCanonDBBeforeBoardDir(t *testing.T) {
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if got, err := canonDB(boardDB(link)); err != nil || got != boardDB(real) {
		t.Fatalf("canonDB: %q %v, want %q", got, err, boardDB(real))
	}
}

// ignoreBoard adds one line, once; it adds nothing only when git already
// ignores every board file, not just the db (a *.db rule leaves the WAL).
func TestIgnoreBoard(t *testing.T) {
	dir := newRepo(t, "")
	os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("bin/"), 0o644)
	if p, err := ignoreBoard(dir); err != nil || p == "" {
		t.Fatalf("first: %q %v", p, err)
	}
	if p, err := ignoreBoard(dir); err != nil || p != "" {
		t.Fatalf("second: %q %v", p, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, ".gitignore")); string(b) != "bin/\n.cutie/\n" {
		t.Fatalf(".gitignore: %q", b)
	}
	other := newRepo(t, "")
	os.WriteFile(filepath.Join(other, ".gitignore"), []byte("db\ndb-wal\n"), 0o644)
	for _, f := range boardFiles {
		os.MkdirAll(filepath.Dir(filepath.Join(other, ".cutie", f)), 0o700)
		os.WriteFile(filepath.Join(other, ".cutie", f), nil, 0o600)
	}
	if p, err := ignoreBoard(other); err != nil || p == "" {
		t.Fatalf("partial rules: %q %v", p, err)
	}
	if out := git(t, other, "status", "--porcelain"); out != "?? .gitignore" {
		t.Fatalf("after partial rules: %q", out)
	}
	all := newRepo(t, "")
	os.WriteFile(filepath.Join(all, ".gitignore"), []byte(".c*\n"), 0o644)
	if p, err := ignoreBoard(all); err != nil || p != "" {
		t.Fatalf("already ignored: %q %v", p, err)
	}
}

// A local board reads nothing from the global config: the repo's project
// mapping is for the server login, so qt init's board works as it is, CLI
// and qt mcp alike (T-99).
func TestLocalIgnoresRepoMapping(t *testing.T) {
	localEnv(t)
	const remote = "git@git.example.com:team/crm.git"
	cfg := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "cutie", "config.json")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(`{"version":2,"repos":{"git.example.com/team/crm":{"project":"CRM"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	repo := newRepo(t, remote)
	r := qtIn(t, repo, nil, "", "init", "--yes").ok(t, "init")
	db := boardDB(repo)
	t.Cleanup(func() { stopDaemon(db) })
	if !strings.Contains(r.out, "(project Main, tickets T-1, T-2, ...)") {
		t.Fatalf("init: %q", r.out)
	}
	if r := qtIn(t, repo, nil, "", "new", "first").ok(t, "new"); r.out != "created T-1\n" {
		t.Fatalf("new: %q", r.out)
	}
	if r := qtIn(t, repo, nil, "", "ls").ok(t, "ls"); !strings.Contains(r.out, "T-1") {
		t.Fatalf("ls: %s", r.out)
	}
	if r := qtIn(t, repo, nil, "", "config", "show").ok(t, "show"); !strings.Contains(r.out, "project  none (every project)\n") {
		t.Fatalf("config show: %s", r.out)
	}
	p, _ := startQT(t, repo, nil, "mcp")
	p.open()
	p.send(rpcCall(2, "create_ticket", map[string]any{"title": "from mcp"}))
	if line, text := p.recv(); !strings.Contains(text, `"id":"T-2"`) {
		t.Fatalf("mcp create_ticket: %s", line)
	}
	if r := qtIn(t, repo, nil, "", "config", "set", "project", "CRM"); r.code == 0 || !strings.Contains(r.err, "a local board ignores the repo's project mapping") {
		t.Fatalf("config set project on a local board: %+v", r)
	}

	// The same repo elsewhere, with the mapped prefix chosen by hand.
	other := newRepo(t, remote)
	qtIn(t, other, nil, "", "init", "--yes", "--prefix", "CRM").ok(t, "init --prefix CRM")
	otherDB := boardDB(other)
	t.Cleanup(func() { stopDaemon(otherDB) })
	if r := qtIn(t, other, nil, "", "new", "x").ok(t, "new CRM"); r.out != "created CRM-1\n" {
		t.Fatalf("new: %q", r.out)
	}
	if r := qtIn(t, other, nil, "", "ls").ok(t, "ls CRM"); !strings.Contains(r.out, "CRM-1") {
		t.Fatalf("ls: %s", r.out)
	}

	// Not even a global config this qt can't read gets in the way.
	if err := os.WriteFile(cfg, []byte(`{"version":99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	qtIn(t, repo, nil, "", "ls").ok(t, "ls with an unreadable global config")
}

// qt attachment add, get, ls and rm move files through a local board's
// socket; stdin works with --name, and qt get lists them too.
func TestLocalAttach(t *testing.T) {
	repo, _ := initBoard(t)
	qtIn(t, repo, nil, "", "new", "x").ok(t, "new")
	if err := os.WriteFile(filepath.Join(repo, "crash.log"), []byte("boom\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := qtIn(t, repo, nil, "", "attachment", "add", "T-1", "crash.log").ok(t, "attach"); r.out != "attached crash.log to T-1 (attachment 1)\n" {
		t.Fatalf("attach: %q", r.out)
	}
	if r := qtIn(t, repo, nil, "piped", "attachment", "add", "T-1", "-", "--name", "out.txt").ok(t, "attach stdin"); r.out != "attached out.txt to T-1 (attachment 2)\n" {
		t.Fatalf("attach stdin: %q", r.out)
	}
	if r := qtIn(t, repo, nil, "", "attachment", "add", "T-1", "-"); r.code == 0 {
		t.Fatal("stdin without --name was accepted")
	}
	if r := qtIn(t, repo, nil, "", "attachment", "get", "T-1", "1").ok(t, "attachment"); r.out != "boom\n" {
		t.Fatalf("attachment to stdout: %q", r.out)
	}
	qtIn(t, repo, nil, "", "attachment", "get", "T-1", "2", "-o", "got.txt").ok(t, "attachment -o")
	if b, _ := os.ReadFile(filepath.Join(repo, "got.txt")); string(b) != "piped" {
		t.Fatalf("attachment -o wrote %q", b)
	}
	if r := qtIn(t, repo, nil, "", "attachment", "get", "T-1", "9", "-o", "none.txt"); r.code == 0 || !strings.Contains(r.err, "not_found") {
		t.Fatalf("missing attachment: %d %q", r.code, r.err)
	} else if _, err := os.Stat(filepath.Join(repo, "none.txt")); err == nil {
		t.Fatal("a failed download left its output file")
	}
	if r := qtIn(t, repo, nil, "", "attachment", "get", "T-1", "9", "-o", "got.txt"); r.code == 0 {
		t.Fatal("missing attachment downloaded")
	} else if b, _ := os.ReadFile(filepath.Join(repo, "got.txt")); string(b) != "piped" {
		t.Fatalf("a failed download over an existing file left %q", b)
	}
	r := qtIn(t, repo, nil, "", "get", "T-1", "-f", "attachments").ok(t, "get")
	if !strings.Contains(r.out, "\nattachments:\n#1 crash.log (5 B, ") || !strings.Contains(r.out, "#2 out.txt (5 B, text/plain; charset=utf-8) ") {
		t.Fatalf("get: %q", r.out)
	}
	if r := qtIn(t, repo, nil, "", "attachment", "ls", "T-1").ok(t, "attachment ls"); !regexp.MustCompile(`^#1 crash\.log \(5 B, [^)]+\) \S+ .+\n#2 out\.txt \(5 B, text/plain; charset=utf-8\) \S+ .+\n$`).MatchString(r.out) {
		t.Fatalf("attachment ls: %q", r.out)
	}
	if r := qtIn(t, repo, nil, "", "attachment", "rm", "T-1", "1", "-y").ok(t, "attachment rm"); r.out != "removed attachment 1 from T-1\n" {
		t.Fatalf("attachment rm: %q", r.out)
	}
	if r := qtIn(t, repo, nil, "", "attachment", "get", "T-1", "1"); r.code == 0 || !strings.Contains(r.err, "not_found") {
		t.Fatalf("removed attachment: %d %q", r.code, r.err)
	}
	if r := qtIn(t, repo, nil, "", "get", "T-1", "-f", "attachments").ok(t, "get"); strings.Contains(r.out, "crash.log") || !strings.Contains(r.out, "#2 out.txt") {
		t.Fatalf("get after rm: %q", r.out)
	}
}

// qt export on a local board: JSON lines to stdout, CSV to a file with -o,
// filtered by status (T-183).
func TestLocalExport(t *testing.T) {
	repo, _ := initBoard(t)
	qtIn(t, repo, nil, "", "new", "first", "-l", "kind:bug").ok(t, "new")
	qtIn(t, repo, nil, "", "new", "second", "--dep", "T-1").ok(t, "new")
	qtIn(t, repo, nil, "", "comment", "T-1", "a note").ok(t, "comment")
	qtIn(t, repo, nil, "", "done", "T-1").ok(t, "done")
	r := qtIn(t, repo, nil, "", "export").ok(t, "export")
	lines := strings.Split(strings.TrimSuffix(r.out, "\n"), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"id":"T-1"`) || !strings.Contains(lines[0], `"body":"a note"`) ||
		!strings.Contains(lines[0], `"labels":["kind:bug"]`) || !strings.Contains(lines[1], `"depends_on":["T-1"]`) {
		t.Fatalf("export: %q", r.out)
	}
	qtIn(t, repo, nil, "", "export", "--format", "csv", "-s", "done", "-o", "out.csv").ok(t, "export -o")
	b, _ := os.ReadFile(filepath.Join(repo, "out.csv"))
	if rows := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n"); len(rows) != 2 || !strings.HasPrefix(rows[0], "id,title,status,") || !strings.HasPrefix(rows[1], "T-1,first,done,done,") {
		t.Fatalf("csv: %q", b)
	}
	if r := qtIn(t, repo, nil, "", "export", "--format", "xml", "-o", "out.csv"); r.code == 0 || !strings.Contains(r.err, "unknown format") {
		t.Fatalf("bad format: %d %q", r.code, r.err)
	} else if b2, _ := os.ReadFile(filepath.Join(repo, "out.csv")); string(b2) != string(b) {
		t.Fatal("a failed export changed its output file")
	}
}

// qt member on a local board: the first write adds its actor, add and rm
// need no credentials, rm unassigns (or reassigns, with --to), and a
// removed actor is refused until re-added (T-129).
func TestLocalMembers(t *testing.T) {
	repo, _ := initBoard(t)
	qtIn(t, repo, nil, "", "new", "a", "--assignee", "impl-1", "--as", "impl-1").ok(t, "new")
	qtIn(t, repo, nil, "", "member", "add", "maya", "--as", "brendan").ok(t, "member add")
	r := qtIn(t, repo, nil, "", "member", "ls").ok(t, "member ls")
	for _, p := range []string{"brendan", "impl-1", "maya"} {
		if !strings.Contains(r.out, p) {
			t.Fatalf("member ls lacks %s: %q", p, r.out)
		}
	}
	r = qtIn(t, repo, nil, "", "member", "rm", "impl-1", "--as", "brendan").ok(t, "member rm")
	if r.out != "removed impl-1; unassigned T-1\n" {
		t.Fatalf("member rm: %q", r.out)
	}
	if r := qtIn(t, repo, nil, "", "new", "b", "--as", "impl-1"); r.code == 0 || !strings.Contains(r.err, "qt member add impl-1") {
		t.Fatalf("removed actor's write: %+v", r)
	}
	if r := qtIn(t, repo, nil, "", "member", "ls", "--all").ok(t, "member ls --all"); !strings.Contains(r.out, "(former)") {
		t.Fatalf("member ls --all: %q", r.out)
	}
	qtIn(t, repo, nil, "", "member", "add", "impl-1", "--as", "brendan").ok(t, "re-add")
	qtIn(t, repo, nil, "", "new", "b", "--as", "impl-1").ok(t, "re-added actor's write")
	// --to hands the open tickets to another member instead (T-162).
	qtIn(t, repo, nil, "", "new", "c", "--assignee", "impl-1", "--as", "impl-1").ok(t, "new c")
	r = qtIn(t, repo, nil, "", "member", "rm", "impl-1", "--to", "maya", "--as", "brendan").ok(t, "member rm --to")
	if r.out != "removed impl-1; reassigned T-3 to maya\n" {
		t.Fatalf("member rm --to: %q", r.out)
	}
	qtIn(t, repo, nil, "", "admin", "verify").ok(t, "verify")
}

// A local daemon delivers outbound webhooks, to localhost too (T-101).
func TestLocalHookDelivers(t *testing.T) {
	repo, db := initBoard(t)
	got := make(chan string, 16)
	rcv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var d hooks.Delivery
		if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
			t.Errorf("delivery: %v", err)
		}
		for _, e := range d.Events {
			got <- e.Type + " " + e.ID
		}
	}))
	defer rcv.Close()
	qtIn(t, repo, nil, "", "new", "first").ok(t, "new") // starts the daemon
	res, err := probe(sockPath(db)).Post("http://qt/v1/hooks", "application/json",
		strings.NewReader(`{"url":"`+rcv.URL+`","filter":{"types":["ticket.created"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 201 {
		t.Fatalf("create hook: %d", res.StatusCode)
	}
	qtIn(t, repo, nil, "", "new", "second").ok(t, "new")
	select {
	case e := <-got:
		if e != "ticket.created T-2" {
			t.Fatalf("delivered %q", e)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no delivery from the local daemon")
	}
	qtIn(t, repo, nil, "", "admin", "verify").ok(t, "verify")
}

// T-161: sockFits takes a path at the platform's limit and refuses one byte
// more, naming it.
func TestSockFits(t *testing.T) {
	max := len(syscall.RawSockaddrUnix{}.Path) - 1
	if err := sockFits("/" + strings.Repeat("s", max-1)); err != nil {
		t.Fatalf("at the limit: %v", err)
	}
	long := "/" + strings.Repeat("s", max)
	if err := sockFits(long); err == nil || !strings.Contains(err.Error(), long) || !strings.Contains(err.Error(), "too long for a Unix socket") {
		t.Fatalf("over the limit: %v", err)
	}
}
