package main

// The Windows side of what local boards and qt serve need from the OS;
// osdep_unix.go is the Unix side (T-254). docs/design.md §12 ("Windows")
// has the reasoning.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// lockOffset is where tryLock's one-byte lock sits: far past the end of
// any lock file. Windows locks are mandatory, so a lock over the pid stamp
// at the start of db.lock or server.lock would stop other processes
// reading it.
const lockOffset = 1<<62 - 1

func lockOverlapped() *windows.Overlapped {
	return &windows.Overlapped{Offset: uint32(lockOffset & 0xffffffff), OffsetHigh: uint32(lockOffset >> 32)}
}

// tryLock takes an exclusive lock on f without waiting: false when another
// process holds it. Windows releases it when f is closed or the process
// dies.
func tryLock(f *os.File) (bool, error) {
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, lockOverlapped())
	if err == nil {
		return true, nil
	}
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
		return false, nil
	}
	return false, err
}

// unlock releases tryLock's lock.
func unlock(f *os.File) {
	windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, lockOverlapped())
}

// ownerOnly does nothing on Windows, which has no umask: restrictDir makes
// the daemon's directory, and so every file it creates there, private.
func ownerOnly() {}

// restrictDir gives dir a protected DACL with one entry: full control for
// the current user, inherited by everything below it. SetNamedSecurityInfo
// also applies it to what dir already holds. The local daemon's socket
// grants admin with no token, and Windows ignores file modes, so this is
// what keeps other users off it: AF_UNIX connect needs write access to the
// socket file, which inherits this DACL. A dir that is private already (any
// start after the first) is left as it is, so the files a running daemon
// holds open are not rewritten.
func restrictDir(dir string) error {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("making %s private: %w", dir, err)
	}
	if private(dir, u.User.Sid) {
		return nil
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.SET_ACCESS,
		Inheritance:       windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(u.User.Sid),
		},
	}}, nil)
	if err != nil {
		return fmt.Errorf("making %s private: %w", dir, err)
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		return fmt.Errorf("making %s private to this user: %w", dir, err)
	}
	return nil
}

// private reports whether path's DACL is protected from inheritance and
// grants only sid.
func private(path string, sid *windows.SID) bool {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	ctrl, _, err := sd.Control()
	if err != nil || ctrl&windows.SE_DACL_PROTECTED == 0 {
		return false
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil || dacl.AceCount == 0 {
		return false
	}
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(dacl, i, &ace) != nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE ||
			!(*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(sid) {
			return false
		}
	}
	return true
}

// detached is how a daemon is started: with no console and in its own
// process group, so it outlives the terminal that started it and a Ctrl+C
// there doesn't reach it.
func detached() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS}
}

// waitGone waits until process pid has exited, or deadline. A daemon frees
// its lock just before it exits, but until then it still holds its log and
// has its board's directory as its working directory, and Windows refuses
// to remove either.
func waitGone(pid int, deadline time.Time) {
	if pid <= 0 {
		return
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return // already gone
	}
	defer windows.CloseHandle(h)
	ms := time.Until(deadline).Milliseconds()
	if ms < 0 {
		ms = 0
	}
	windows.WaitForSingleObject(h, uint32(ms))
}

// sockBeside reports whether db's socket may go next to it (when the path
// fits): only in a .cutie directory, which is cutie's own, so the daemon
// may make it private. Any other directory is the user's, and its DACL is
// left alone: the socket goes in the private per-user dir instead.
func sockBeside(db string) bool { return filepath.Base(filepath.Dir(db)) == boardDir }

// sockDirName names the per-user socket dir under sockBase, which is the
// user's own already.
func sockDirName() string { return "cutie" }

// sockHint ends sockFits' error: how to get a shorter socket path.
func sockHint() string { return "move the repo to a shorter path" }

// defaultSockBase is the user's local application data folder, asked of
// Windows rather than read from LOCALAPPDATA: the same answer in every
// process of the user's, whatever its environment (T-158).
func defaultSockBase() string {
	if dir, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0); err == nil {
		return dir
	}
	if dir, err := os.UserCacheDir(); err == nil {
		return dir
	}
	return os.TempDir()
}

// dataDirError explains a data directory qt serve can't write to.
func dataDirError(dataDir string, err error) error {
	return fmt.Errorf("data directory %s is not writable by this user: %w\n"+
		"hint: give this user write access to it, or run qt as a user who has it", dataDir, err)
}
