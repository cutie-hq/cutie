package blob

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const ws = "ws_test"

func newFS(t *testing.T) (*FS, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "blobs")
	s, err := NewFS(root)
	if err != nil {
		t.Fatal(err)
	}
	return s, root
}

func sumOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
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

func read(t *testing.T, s Store, sum string) ([]byte, Info) {
	t.Helper()
	rc, info, err := s.Get(context.Background(), ws, sum)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	return b, info
}

func TestRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, root := newFS(t)
	data := bytes.Repeat([]byte("attachment "), 10_000) // > one copy buffer
	info, err := s.Put(ctx, ws, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if info.SHA256 != sumOf(data) || info.Size != int64(len(data)) {
		t.Fatalf("info %+v", info)
	}
	if got := files(t, root); len(got) != 1 || got[0] != filepath.Join(ws, info.SHA256[:2], info.SHA256[2:]) {
		t.Fatalf("layout: %v", got)
	}
	if ok, err := s.Exists(ctx, ws, info.SHA256); !ok || err != nil {
		t.Fatalf("exists: %v %v", ok, err)
	}
	if b, got := read(t, s, info.SHA256); !bytes.Equal(b, data) || got != info {
		t.Fatalf("get: %d bytes, %+v", len(b), got)
	}
	// Workspaces are separate.
	if ok, _ := s.Exists(ctx, "other", info.SHA256); ok {
		t.Fatal("blob visible in another workspace")
	}

	if err := s.Delete(ctx, ws, info.SHA256); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Exists(ctx, ws, info.SHA256); ok || err != nil {
		t.Fatalf("exists after delete: %v %v", ok, err)
	}
	if _, _, err := s.Get(ctx, ws, info.SHA256); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get after delete: %v", err)
	}
	if err := s.Delete(ctx, ws, info.SHA256); err != nil {
		t.Fatalf("delete absent: %v", err)
	}

	// The empty blob is a blob.
	empty, err := s.Put(ctx, ws, strings.NewReader(""))
	if err != nil || empty.Size != 0 || empty.SHA256 != sumOf(nil) {
		t.Fatalf("empty: %+v %v", empty, err)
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
	second, err := s.Put(ctx, ws, strings.NewReader("same bytes"))
	if err != nil || second != first {
		t.Fatalf("second put: %+v %v (first %+v)", second, err, first)
	}
	after, _ := os.Stat(p)
	if !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("dedupe rewrote the blob")
	}
	if got := files(t, root); len(got) != 1 {
		t.Fatalf("files: %v", got)
	}
}

type failAfter struct {
	r   io.Reader
	n   int
	err error
}

func (f *failAfter) Read(p []byte) (int, error) {
	if f.n <= 0 {
		return 0, f.err
	}
	if len(p) > f.n {
		p = p[:f.n]
	}
	n, err := f.r.Read(p)
	f.n -= n
	return n, err
}

// A reader that fails part-way (a dropped upload, a size cap) or a
// cancelled context leaves nothing behind: no blob, no temp file.
func TestTornWrite(t *testing.T) {
	data := bytes.Repeat([]byte("x"), 200_000)
	boom := errors.New("connection reset")
	s, root := newFS(t)

	_, err := s.Put(context.Background(), ws, &failAfter{r: bytes.NewReader(data), n: 100_000, err: boom})
	if !errors.Is(err, boom) {
		t.Fatalf("put: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Put(ctx, ws, bytes.NewReader(data)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled put: %v", err)
	}
	if got := files(t, root); len(got) != 0 {
		t.Fatalf("left behind: %v", got)
	}
	if ok, _ := s.Exists(context.Background(), ws, sumOf(data)); ok {
		t.Fatal("partial blob visible")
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

func TestConcurrentSamePut(t *testing.T) {
	s, root := newFS(t)
	data := bytes.Repeat([]byte("race"), 50_000)
	var wg sync.WaitGroup
	sums := make([]string, 8)
	errs := make([]error, 8)
	for i := range sums {
		wg.Go(func() {
			info, err := s.Put(context.Background(), ws, bytes.NewReader(data))
			sums[i], errs[i] = info.SHA256, err
		})
	}
	wg.Wait()
	for i := range sums {
		if errs[i] != nil || sums[i] != sumOf(data) {
			t.Fatalf("put %d: %s %v", i, sums[i], errs[i])
		}
	}
	if got := files(t, root); len(got) != 1 {
		t.Fatalf("files: %v", got)
	}
	if b, _ := read(t, s, sumOf(data)); !bytes.Equal(b, data) {
		t.Fatal("content differs")
	}
}

// Malformed ids never reach the filesystem.
func TestInvalid(t *testing.T) {
	ctx := context.Background()
	s, root := newFS(t)
	good := sumOf([]byte("x"))
	for _, w := range []string{"", ".", "..", "../x", "a/b", "WS", strings.Repeat("a", 65)} {
		if _, err := s.Put(ctx, w, strings.NewReader("x")); !errors.Is(err, ErrInvalid) {
			t.Errorf("put ws %q: %v", w, err)
		}
		if _, err := s.Exists(ctx, w, good); !errors.Is(err, ErrInvalid) {
			t.Errorf("exists ws %q: %v", w, err)
		}
	}
	for _, sum := range []string{"", "ab", "../" + good[3:], strings.ToUpper(good), good + "0", good[:63] + "g"} {
		if _, _, err := s.Get(ctx, ws, sum); !errors.Is(err, ErrInvalid) {
			t.Errorf("get sum %q: %v", sum, err)
		}
		if err := s.Delete(ctx, ws, sum); !errors.Is(err, ErrInvalid) {
			t.Errorf("delete sum %q: %v", sum, err)
		}
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("root touched: %v", entries)
	}
	if entries, _ := os.ReadDir(filepath.Dir(root)); len(entries) != 1 {
		t.Fatalf("outside root touched: %v", entries)
	}
}
