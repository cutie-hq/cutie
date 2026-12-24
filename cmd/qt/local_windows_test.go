package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// T-254: on Windows, which ignores file modes, a local board's .cutie/ has a
// protected DACL that grants the current user alone, and the db and the
// no-token socket inside inherit it. The board works end to end: qt init
// starts the daemon, a write and a read go through its socket.
func TestLocalBoardOwnerOnly(t *testing.T) {
	repo, db := initBoard(t)
	qtIn(t, repo, nil, "", "new", "on windows").ok(t, "new")
	if r := qtIn(t, repo, nil, "", "ls").ok(t, "ls"); !strings.Contains(r.out, "on windows") {
		t.Fatalf("ls: %s", r.out)
	}
	sock := sockPath(db)
	if sock != db+".sock" {
		t.Fatalf("socket %s, want it beside the db in .cutie", sock)
	}
	checkOwnerOnly(t, filepath.Dir(db), true)
	checkOwnerOnly(t, db, false)
	checkOwnerOnly(t, sock, false)
}

// restrictDir makes a directory private to the current user, files made in
// it afterwards included; a db outside a .cutie directory gets its socket in
// the per-user dir, never in a directory of the user's (whose DACL qt leaves
// alone).
func TestRestrictDir(t *testing.T) {
	dir := t.TempDir()
	if err := restrictDir(dir); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, "f")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	checkOwnerOnly(t, dir, true)
	checkOwnerOnly(t, f, false)

	t.Setenv("CUTIE_TEST_SOCK_DIR", t.TempDir())
	db := filepath.Join(t.TempDir(), "board.db")
	if got, want := filepath.Dir(sockPath(db)), filepath.Join(os.Getenv("CUTIE_TEST_SOCK_DIR"), sockDirName()); got != want {
		t.Fatalf("socket of a db outside .cutie in %s, want %s", got, want)
	}
}

// checkOwnerOnly fails unless path's DACL is a non-empty list of grants to
// the current user only (protected from inheritance when protected).
// Reparse points (the socket) are opened as themselves.
func checkOwnerOnly(t *testing.T, path string, protected bool) {
	t.Helper()
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	defer windows.CloseHandle(h)
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	if protected {
		ctrl, _, err := sd.Control()
		if err != nil || ctrl&windows.SE_DACL_PROTECTED == 0 {
			t.Errorf("%s: DACL not protected from inheritance (control %#x, %v)", path, ctrl, err)
		}
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatalf("%s: no DACL (everyone has access): %v", path, err)
	}
	if dacl.AceCount == 0 {
		t.Fatalf("%s: empty DACL", path)
	}
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			t.Fatalf("%s: ACE %d: %v", path, i, err)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || !sid.Equals(u.User.Sid) {
			t.Errorf("%s: ACE %d (type %d) grants %s, want only %s", path, i, ace.Header.AceType, sid, u.User.Sid)
		}
	}
}
