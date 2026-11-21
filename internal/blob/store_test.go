package blob

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
)

// The Store contract, run against every backend through the interface
// only. Backend-specific checks (files on disk, object keys) live next to
// each backend's tests.

const ws = "ws_test"

func sumOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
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

// testStore runs the contract; mk returns a fresh, empty store.
func testStore(t *testing.T, mk func(t *testing.T) Store) {
	t.Run("RoundTrip", func(t *testing.T) { storeRoundTrip(t, mk(t)) })
	t.Run("Dedupe", func(t *testing.T) { storeDedupe(t, mk(t)) })
	t.Run("ConcurrentSamePut", func(t *testing.T) { storeConcurrentSamePut(t, mk(t)) })
	t.Run("FailedPut", func(t *testing.T) { storeFailedPut(t, mk(t)) })
	t.Run("Invalid", func(t *testing.T) { storeInvalid(t, mk(t)) })
}

func storeRoundTrip(t *testing.T, s Store) {
	ctx := context.Background()
	data := bytes.Repeat([]byte("attachment "), 10_000) // > one copy buffer
	info, err := s.Put(ctx, ws, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if info.SHA256 != sumOf(data) || info.Size != int64(len(data)) {
		t.Fatalf("info %+v", info)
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
	if _, _, err := s.Get(ctx, "other", info.SHA256); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get from another workspace: %v", err)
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
	if b, got := read(t, s, empty.SHA256); len(b) != 0 || got != empty {
		t.Fatalf("get empty: %q %+v", b, got)
	}
}

// A second Put of the same bytes reports the same blob.
func storeDedupe(t *testing.T, s Store) {
	ctx := context.Background()
	first, err := s.Put(ctx, ws, strings.NewReader("same bytes"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Put(ctx, ws, strings.NewReader("same bytes"))
	if err != nil || second != first {
		t.Fatalf("second put: %+v %v (first %+v)", second, err, first)
	}
	if b, _ := read(t, s, first.SHA256); string(b) != "same bytes" {
		t.Fatalf("got %q", b)
	}
}

func storeConcurrentSamePut(t *testing.T, s Store) {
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
	if b, _ := read(t, s, sumOf(data)); !bytes.Equal(b, data) {
		t.Fatal("content differs")
	}
}

// A reader that fails part-way (a dropped upload, a size cap) or a
// cancelled context leaves no blob visible.
func storeFailedPut(t *testing.T, s Store) {
	data := bytes.Repeat([]byte("x"), 200_000)
	boom := errors.New("connection reset")
	_, err := s.Put(context.Background(), ws, &failAfter{r: bytes.NewReader(data), n: 100_000, err: boom})
	if !errors.Is(err, boom) {
		t.Fatalf("put: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Put(ctx, ws, bytes.NewReader(data)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled put: %v", err)
	}
	if ok, err := s.Exists(context.Background(), ws, sumOf(data)); ok || err != nil {
		t.Fatalf("partial blob visible: %v %v", ok, err)
	}
}

func storeInvalid(t *testing.T, s Store) {
	ctx := context.Background()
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
}
