package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

// localEnv isolates qt from the user's config and environment, and makes
// stray daemons exit soon.
func localEnv(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, k := range []string{"QT_URL", "QT_TOKEN", "QT_DB", "QT_AS", "QT_TEST_VERSION"} {
		t.Setenv(k, "")
	}
	t.Setenv("QT_DAEMON_IDLE", "1m")
}

// initBoard runs qt init in a new repo and returns the repo and its db; the
// daemon is stopped when the test ends.
func initBoard(t *testing.T) (repo, db string) {
	t.Helper()
	localEnv(t)
	repo = newRepo(t, "")
	r := qtIn(t, repo, nil, "", "init", "--yes").ok(t, "init")
	db = filepath.Join(repo, "qt.db")
	t.Cleanup(func() { stopDaemon(db) })
	if !strings.HasPrefix(r.out, "Created "+db+" (project Main, tickets T-1, T-2, ...)\nAdded qt.db* to ") {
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
	if b, _ := os.ReadFile(filepath.Join(repo, ".gitignore")); string(b) != "qt.db*\n" {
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

// A linked worktree uses the main checkout's board; --global and QT_DB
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
	if r := qtIn(t, repo, nil, "", "--global", "me").ok(t, "--global me"); !strings.HasPrefix(r.out, "root (admin) ") {
		t.Fatalf("--global: %s", r.out)
	}
	if r := qtIn(t, repo, nil, "", "me", "--as", "impl-1").ok(t, "me"); !strings.HasPrefix(r.out, "impl-1 (admin) ") {
		t.Fatalf("local wins over the login: %s", r.out)
	}
	if r := qtIn(t, repo, nil, "", "--global", "me", "--as", "x"); r.code == 0 || !strings.Contains(r.err, "--as works only on a local board") {
		t.Fatalf("--as on a server: %+v", r)
	}
	if r := qtIn(t, repo, []string{"QT_AS=Bad Name"}, "", "me"); r.code == 0 || !strings.Contains(r.err, `actor "Bad Name"`) {
		t.Fatalf("bad actor: %+v", r)
	}

	// QT_DB names another board; with QT_URL too it is ambiguous.
	other := newRepo(t, "")
	qtIn(t, other, nil, "", "init", "--yes", "--prefix", "OPS").ok(t, "init other")
	otherDB := filepath.Join(other, "qt.db")
	t.Cleanup(func() { stopDaemon(otherDB) })
	if r := qtIn(t, repo, []string{"QT_DB=" + otherDB}, "", "new", "x").ok(t, "QT_DB new"); r.out != "created OPS-1\n" {
		t.Fatalf("QT_DB: %s", r.out)
	}
	if r := qtIn(t, repo, []string{"QT_DB=" + otherDB, "QT_URL=" + srvURL}, "", "me"); r.code == 0 || !strings.Contains(r.err, "unset one") {
		t.Fatalf("QT_DB and QT_URL: %+v", r)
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
	// The daemon opens its blob store beside the db, inside the qt.db* ignore.
	if fi, err := os.Stat(db + ".blobs"); err != nil || !fi.IsDir() {
		t.Fatalf("qt.db.blobs: %v", err)
	}
	if err := exec.Command("git", "-C", repo, "check-ignore", "-q", "qt.db.blobs").Run(); err != nil {
		t.Fatalf("qt.db.blobs is not ignored: %v", err)
	}

	// Another version replaces it.
	old, _ := getInfo(sock)
	qtIn(t, repo, []string{"QT_TEST_VERSION=v2"}, "", "ls").ok(t, "ls as v2")
	info, err := getInfo(sock)
	if err != nil || info.Version != "v2" || info.PID == old.PID {
		t.Fatalf("after v2: %+v %v (was %+v)", info, err, old)
	}
	// The same version reuses it.
	qtIn(t, repo, []string{"QT_TEST_VERSION=v2"}, "", "ls").ok(t, "ls as v2 again")
	if again, _ := getInfo(sock); again == nil || again.PID != info.PID {
		t.Fatalf("v2 again: %+v", again)
	}

	// Idle exit.
	stopDaemon(db)
	qtIn(t, repo, []string{"QT_DAEMON_IDLE=300ms"}, "", "ls").ok(t, "ls")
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

// ignoreBoard adds one line, once; it adds nothing only when git already
// ignores every board file, not just qt.db (a *.db rule leaves the WAL).
func TestIgnoreBoard(t *testing.T) {
	dir := newRepo(t, "")
	os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("bin/"), 0o644)
	if p, err := ignoreBoard(dir); err != nil || p == "" {
		t.Fatalf("first: %q %v", p, err)
	}
	if p, err := ignoreBoard(dir); err != nil || p != "" {
		t.Fatalf("second: %q %v", p, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, ".gitignore")); string(b) != "bin/\nqt.db*\n" {
		t.Fatalf(".gitignore: %q", b)
	}
	other := newRepo(t, "")
	os.WriteFile(filepath.Join(other, ".gitignore"), []byte("*.db\n*.db-wal\n"), 0o644)
	for _, f := range boardFiles {
		os.WriteFile(filepath.Join(other, f), nil, 0o600)
	}
	if p, err := ignoreBoard(other); err != nil || p == "" {
		t.Fatalf("*.db: %q %v", p, err)
	}
	if out := git(t, other, "status", "--porcelain"); out != "?? .gitignore" {
		t.Fatalf("after *.db: %q", out)
	}
	all := newRepo(t, "")
	os.WriteFile(filepath.Join(all, ".gitignore"), []byte("qt.*\n"), 0o644)
	if p, err := ignoreBoard(all); err != nil || p != "" {
		t.Fatalf("already ignored: %q %v", p, err)
	}
}
