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
	testStore(t, func(t *testing.T) backend {
		s, root := newFS(t)
		return backend{s, func(t *testing.T) []string { return files(t, root) }}
	})
}

func TestLayout(t *testing.T) {
	s, root := newFS(t)
	info, err := s.Put(context.Background(), ws, strings.NewReader("attachment"))
	if err != nil {
		t.Fatal(err)
	}
	if got := files(t, root); len(got) != 1 || got[0] != filepath.Join(ws, info.Object[:2], info.Object[2:]) {
		t.Fatalf("layout: %v", got)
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
// Put still lands.
func TestCrashLeftover(t *testing.T) {
	ctx := context.Background()
	s, root := newFS(t)
	data := []byte("complete")
	os.MkdirAll(filepath.Join(root, ws), 0o750)
	if err := os.WriteFile(filepath.Join(root, ws, ".tmp-123"), data[:3], 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := s.Put(ctx, ws, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := read(t, s, info.Object); !bytes.Equal(b, data) {
		t.Fatalf("got %q", b)
	}
	if got := files(t, root); len(got) != 2 {
		t.Fatalf("files: %v", got)
	}
}

// Objects survive reopening the store (a server restart).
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
	if b, size := read(t, s2, info.Object); string(b) != "durable" || size != info.Size {
		t.Fatalf("after restart: %q %d", b, size)
	}
}

// Racing Puts of the same bytes leave one file each and no temp files.
func TestConcurrentSamePut(t *testing.T) {
	s, root := newFS(t)
	data := bytes.Repeat([]byte("race"), 50_000)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { s.Put(context.Background(), ws, bytes.NewReader(data)) })
	}
	wg.Wait()
	got := files(t, root)
	if len(got) != 8 {
		t.Fatalf("files: %v", got)
	}
	for _, f := range got {
		if strings.Contains(f, ".tmp-") {
			t.Fatalf("temp file left: %v", got)
		}
	}
}

// Malformed ids never reach the filesystem.
func TestInvalid(t *testing.T) {
	s, root := newFS(t)
	storeInvalid(t, backend{Store: s})
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("root touched: %v", entries)
	}
	if entries, _ := os.ReadDir(filepath.Dir(root)); len(entries) != 1 {
		t.Fatalf("outside root touched: %v", entries)
	}
}
