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

// The Store contract, run against every backend through the interface,
// plus a listing of what the backend holds so a test can see that nothing
// was left behind. Backend-specific checks (files on disk, object keys)
// live next to each backend's tests.

const ws = "ws_test"

// backend is a fresh, empty store and a listing of everything it holds
// (files or keys, in any order).
type backend struct {
	Store
	stored func(t *testing.T) []string
}

func sumOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func read(t *testing.T, s Store, object string) ([]byte, int64) {
	t.Helper()
	rc, size, err := s.Get(context.Background(), ws, object)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	return b, size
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
func testStore(t *testing.T, mk func(t *testing.T) backend) {
	t.Run("RoundTrip", func(t *testing.T) { storeRoundTrip(t, mk(t)) })
	t.Run("NoDedupe", func(t *testing.T) { storeNoDedupe(t, mk(t)) })
	t.Run("ConcurrentSamePut", func(t *testing.T) { storeConcurrentSamePut(t, mk(t)) })
	t.Run("FailedPut", func(t *testing.T) { storeFailedPut(t, mk(t)) })
	t.Run("Invalid", func(t *testing.T) { storeInvalid(t, mk(t)) })
}

func storeRoundTrip(t *testing.T, s backend) {
	ctx := context.Background()
	data := bytes.Repeat([]byte("attachment "), 10_000) // > one copy buffer
	info, err := s.Put(ctx, ws, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if info.SHA256 != sumOf(data) || info.Size != int64(len(data)) || checkObject(info.Object) != nil {
		t.Fatalf("info %+v", info)
	}
	if ok, err := s.Exists(ctx, ws, info.Object); !ok || err != nil {
		t.Fatalf("exists: %v %v", ok, err)
	}
	if b, size := read(t, s, info.Object); !bytes.Equal(b, data) || size != info.Size {
		t.Fatalf("get: %d bytes, size %d", len(b), size)
	}
	// Workspaces are separate.
	if ok, _ := s.Exists(ctx, "other", info.Object); ok {
		t.Fatal("object visible in another workspace")
	}
	if _, _, err := s.Get(ctx, "other", info.Object); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get from another workspace: %v", err)
	}

	if err := s.Delete(ctx, ws, info.Object); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Exists(ctx, ws, info.Object); ok || err != nil {
		t.Fatalf("exists after delete: %v %v", ok, err)
	}
	if _, _, err := s.Get(ctx, ws, info.Object); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get after delete: %v", err)
	}
	if err := s.Delete(ctx, ws, info.Object); err != nil {
		t.Fatalf("delete absent: %v", err)
	}

	// The empty object is an object.
	empty, err := s.Put(ctx, ws, strings.NewReader(""))
	if err != nil || empty.Size != 0 || empty.SHA256 != sumOf(nil) {
		t.Fatalf("empty: %+v %v", empty, err)
	}
	if b, size := read(t, s, empty.Object); len(b) != 0 || size != 0 {
		t.Fatalf("get empty: %q %d", b, size)
	}
}

// A second Put of the same bytes stores a second object, so deleting one
// never takes the other's bytes.
func storeNoDedupe(t *testing.T, s backend) {
	ctx := context.Background()
	first, err := s.Put(ctx, ws, strings.NewReader("same bytes"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Put(ctx, ws, strings.NewReader("same bytes"))
	if err != nil {
		t.Fatal(err)
	}
	if second.Object == first.Object || second.SHA256 != first.SHA256 || second.Size != first.Size {
		t.Fatalf("second put %+v, first %+v", second, first)
	}
	if got := s.stored(t); len(got) != 2 {
		t.Fatalf("stored %v, want 2 objects", got)
	}
	if err := s.Delete(ctx, ws, first.Object); err != nil {
		t.Fatal(err)
	}
	if b, _ := read(t, s, second.Object); string(b) != "same bytes" {
		t.Fatalf("got %q", b)
	}
}

// Racing Puts of the same bytes each get their own object.
func storeConcurrentSamePut(t *testing.T, s backend) {
	data := bytes.Repeat([]byte("race"), 50_000)
	var wg sync.WaitGroup
	infos := make([]Info, 8)
	errs := make([]error, 8)
	for i := range infos {
		wg.Go(func() { infos[i], errs[i] = s.Put(context.Background(), ws, bytes.NewReader(data)) })
	}
	wg.Wait()
	seen := map[string]bool{}
	for i, info := range infos {
		if errs[i] != nil || info.SHA256 != sumOf(data) || seen[info.Object] {
			t.Fatalf("put %d: %+v %v", i, info, errs[i])
		}
		seen[info.Object] = true
		if b, _ := read(t, s, info.Object); !bytes.Equal(b, data) {
			t.Fatalf("put %d: content differs", i)
		}
	}
	if got := s.stored(t); len(got) != len(infos) {
		t.Fatalf("stored %d, want %d", len(got), len(infos))
	}
}

// A reader that fails part-way (a dropped upload, a size cap) or a
// cancelled context leaves nothing stored.
func storeFailedPut(t *testing.T, s backend) {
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
	if got := s.stored(t); len(got) != 0 {
		t.Fatalf("left behind: %v", got)
	}
}

func storeInvalid(t *testing.T, s backend) {
	ctx := context.Background()
	good := strings.Repeat("ab", objectLen/2)
	for _, w := range []string{"", ".", "..", "../x", "a/b", "WS", strings.Repeat("a", 65)} {
		if _, err := s.Put(ctx, w, strings.NewReader("x")); !errors.Is(err, ErrInvalid) {
			t.Errorf("put ws %q: %v", w, err)
		}
		if _, err := s.Exists(ctx, w, good); !errors.Is(err, ErrInvalid) {
			t.Errorf("exists ws %q: %v", w, err)
		}
	}
	for _, o := range []string{"", "ab", "../" + good[3:], strings.ToUpper(good), good + "0", good[:31] + "g", sumOf([]byte("x"))} {
		if _, _, err := s.Get(ctx, ws, o); !errors.Is(err, ErrInvalid) {
			t.Errorf("get object %q: %v", o, err)
		}
		if err := s.Delete(ctx, ws, o); !errors.Is(err, ErrInvalid) {
			t.Errorf("delete object %q: %v", o, err)
		}
	}
}
