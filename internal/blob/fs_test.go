package blob

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func newFS(t *testing.T) (*FS, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "blobs")
	s, err := NewFS(root)
	if err != nil {
		t.Fatal(err)
	}
	return s, root
}

// files lists every regular file under dir, relative to it.
func files(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, rel)
		}
		return nil
	})
	return out
}

func TestFSStore(t *testing.T) {
	testStore(t, func(t *testing.T) Store { s, _ := newFS(t); return s })
}

func TestLayout(t *testing.T) {
	s, root := newFS(t)
	info, err := s.Put(context.Background(), ws, strings.NewReader("attachment"))
	if err != nil {
		t.Fatal(err)
	}
	if got := files(t, root); len(got) != 1 || got[0] != filepath.Join(ws, info.SHA256[:2], info.SHA256[2:]) {
		t.Fatalf("layout: %v", got)
	}
}

// A second Put of the same bytes leaves the stored file alone.
func TestDedupe(t *testing.T) {
	ctx := context.Background()
	s, root := newFS(t)
	first, err := s.Put(ctx, ws, strings.NewReader("same bytes"))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, ws, first.SHA256[:2], first.SHA256[2:])
	before, _ := os.Stat(p)
	if _, err := s.Put(ctx, ws, strings.NewReader("same bytes")); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(p)
	if !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("dedupe rewrote the blob")
	}
	if got := files(t, root); len(got) != 1 {
		t.Fatalf("files: %v", got)
	}
}

// A failed or cancelled Put leaves no temp file behind.
func TestTornWrite(t *testing.T) {
	data := bytes.Repeat([]byte("x"), 200_000)
	boom := errors.New("connection reset")
	s, root := newFS(t)
	s.Put(context.Background(), ws, &failAfter{r: bytes.NewReader(data), n: 100_000, err: boom})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.Put(ctx, ws, bytes.NewReader(data))
	if got := files(t, root); len(got) != 0 {
		t.Fatalf("left behind: %v", got)
	}
}

// A crash mid-Put leaves a temp file that no read ever sees, and a later
// Put of the same content still lands.
func TestCrashLeftover(t *testing.T) {
	ctx := context.Background()
	s, root := newFS(t)
	data := []byte("complete")
	sum := sumOf(data)
	os.MkdirAll(filepath.Join(root, ws), 0o750)
	if err := os.WriteFile(filepath.Join(root, ws, ".tmp-123"), data[:3], 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.Exists(ctx, ws, sum); ok {
		t.Fatal("temp file visible")
	}
	if _, err := s.Put(ctx, ws, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if b, _ := read(t, s, sum); !bytes.Equal(b, data) {
		t.Fatalf("got %q", b)
	}
}

// Blobs survive reopening the store (a server restart).
func TestRestart(t *testing.T) {
	s, root := newFS(t)
	info, err := s.Put(context.Background(), ws, strings.NewReader("durable"))
	if err != nil {
		t.Fatal(err)
	}
	s2, err := NewFS(root)
	if err != nil {
		t.Fatal(err)
	}
	if b, got := read(t, s2, info.SHA256); string(b) != "durable" || got != info {
		t.Fatalf("after restart: %q %+v", b, got)
	}
}

// Racing Puts of one blob leave exactly one file and no temp files.
func TestConcurrentSamePut(t *testing.T) {
	s, root := newFS(t)
	data := bytes.Repeat([]byte("race"), 50_000)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { s.Put(context.Background(), ws, bytes.NewReader(data)) })
	}
	wg.Wait()
	if got := files(t, root); len(got) != 1 {
		t.Fatalf("files: %v", got)
	}
}

// Malformed ids never reach the filesystem.
func TestInvalid(t *testing.T) {
	s, root := newFS(t)
	storeInvalid(t, s)
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("root touched: %v", entries)
	}
	if entries, _ := os.ReadDir(filepath.Dir(root)); len(entries) != 1 {
		t.Fatalf("outside root touched: %v", entries)
	}
}
