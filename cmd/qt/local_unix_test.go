//go:build unix

package main

// Tests of a board deleted under its running daemon (rm -rf .cutie). They
// can't run on Windows, which refuses to delete files a process holds
// open: there, the daemon must exit before its board can be removed
// (T-254).

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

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
