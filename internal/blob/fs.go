package blob

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
)

// FS is the filesystem Store: <root>/<ws>/<object[:2]>/<object[2:]>.
//
// A Put streams into a temp file (.tmp-*) in <root>/<ws>, fsyncs it, and
// renames it to a new object name, so an object path only ever holds
// complete bytes; a crash mid-Put leaves a .tmp-* file and nothing else.
// Everything is fsynced whatever the server's --sync mode, because the
// event that references an object is committed after it.
type FS struct {
	root string
}

var _ Store = (*FS)(nil)

// NewFS opens (creating if needed) the store rooted at root.
func NewFS(root string) (*FS, error) {
	if err := os.MkdirAll(root, 0o750); err != nil {
		return nil, err
	}
	return &FS{root: root}, nil
}

func (s *FS) path(ws, object string) (string, error) {
	if err := checkWS(ws); err != nil {
		return "", err
	}
	if err := checkObject(object); err != nil {
		return "", err
	}
	return filepath.Join(s.root, ws, object[:2], object[2:]), nil
}

func (s *FS) Put(ctx context.Context, ws string, r io.Reader) (Info, error) {
	if err := checkWS(ws); err != nil {
		return Info{}, err
	}
	object, err := newObject()
	if err != nil {
		return Info{}, err
	}
	wsDir := filepath.Join(s.root, ws)
	if err := mkdirSynced(wsDir); err != nil {
		return Info{}, err
	}
	f, err := os.CreateTemp(wsDir, ".tmp-*")
	if err != nil {
		return Info{}, err
	}
	tmp := f.Name()
	done := false
	defer func() {
		if !done {
			f.Close()
			os.Remove(tmp)
		}
	}()

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), ctxReader{ctx, r})
	if err != nil {
		return Info{}, err
	}
	if err := f.Sync(); err != nil {
		return Info{}, err
	}
	if err := f.Close(); err != nil {
		return Info{}, err
	}
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	shard := filepath.Join(wsDir, object[:2])
	if err := mkdirSynced(shard); err != nil {
		return Info{}, err
	}
	if err := os.Rename(tmp, filepath.Join(shard, object[2:])); err != nil {
		return Info{}, err
	}
	done = true
	return Info{Object: object, SHA256: hex.EncodeToString(h.Sum(nil)), Size: n}, syncDir(shard)
}

func (s *FS) Get(_ context.Context, ws, object string) (io.ReadCloser, int64, error) {
	p, err := s.path(ws, object)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, ErrNotFound
	}
	if err != nil {
		return nil, 0, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	// The *os.File is an io.ReadSeeker too (for http.ServeContent).
	return f, st.Size(), nil
}

func (s *FS) Delete(_ context.Context, ws, object string) error {
	p, err := s.path(ws, object)
	if err != nil {
		return err
	}
	// Empty shard directories stay: removing one would race a concurrent
	// Put between its mkdir and rename.
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (s *FS) Exists(_ context.Context, ws, object string) (bool, error) {
	p, err := s.path(ws, object)
	if err != nil {
		return false, err
	}
	_, err = os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// mkdirSynced creates dir if it is missing and fsyncs its parent so the new
// entry survives a power loss. Its parent must exist.
func mkdirSynced(dir string) error {
	err := os.Mkdir(dir, 0o750)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return syncDir(filepath.Dir(dir))
}

// syncDir fsyncs dir, so the entries made in it survive a power loss.
// Windows can't flush a directory (FlushFileBuffers needs a writable
// handle, and a directory opens read-only); NTFS journals its metadata, so
// there it does nothing.
func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
