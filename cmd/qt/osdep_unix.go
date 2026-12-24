//go:build unix

package main

// The Unix side of what local boards and qt serve need from the OS;
// osdep_windows.go is the Windows side (T-254).

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// tryLock takes an exclusive flock on f without waiting: false when
// another process holds it. The kernel releases it when f is closed or the
// process dies.
func tryLock(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	return false, err
}

// unlock releases tryLock's lock.
func unlock(f *os.File) { syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }

// ownerOnly makes the files this process creates from now on private to
// its user: the db, its WAL and the socket.
func ownerOnly() { syscall.Umask(0o077) }

// restrictDir makes dir private to the current user. On Unix the umask
// (ownerOnly) and the socket's own 0600 already do that.
func restrictDir(string) error { return nil }

// detached is how a daemon is started: in its own session, so it outlives
// the terminal that started it.
func detached() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

// waitGone waits until process pid has exited. On Unix a daemon whose lock
// is free holds nothing that stops its board's files being removed.
func waitGone(int, time.Time) {}

// sockBeside reports whether db's socket may go next to it (when the path
// fits): always, on Unix, where the socket is 0600 wherever it is.
func sockBeside(string) bool { return true }

// sockDirName names the per-user socket dir under sockBase.
func sockDirName() string { return fmt.Sprintf("cutie-%d", os.Getuid()) }

// sockHint ends sockFits' error: how to get a shorter socket path.
func sockHint() string {
	return fmt.Sprintf("shorten HOME, give the user a 0700 /run/user/%d of their own, or move the repo to a shorter path", os.Getuid())
}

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

// dataDirError explains a data directory qt serve can't write to.
func dataDirError(dataDir string, err error) error {
	owner := ""
	if fi, serr := os.Stat(dataDir); serr == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			owner = fmt.Sprintf(" (owned by %d:%d)", st.Uid, st.Gid)
		}
	}
	return fmt.Errorf("data directory %s%s is not writable by uid %d: %w\n"+
		"hint: chown the directory to uid %d, or run qt as its owner (Compose: CUTIE_UID/CUTIE_GID)",
		dataDir, owner, os.Getuid(), err, os.Getuid())
}
