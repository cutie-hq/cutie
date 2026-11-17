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
)

// FS is the filesystem Store: <root>/<ws>/<sum[:2]>/<sum[2:]>.
//
// A Put streams into a temp file (.tmp-*) in <root>/<ws>, fsyncs it, and
// renames it into place, so a hash path only ever holds complete bytes; a
// crash mid-Put leaves a .tmp-* file and nothing else. Everything is
// fsynced whatever the server's --sync mode, because the event that
// references a blob is committed after it.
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

func (s *FS) path(ws, sum string) (string, error) {
	if err := checkWS(ws); err != nil {
		return "", err
	}
	if err := checkSum(sum); err != nil {
		return "", err
	}
	return filepath.Join(s.root, ws, sum[:2], sum[2:]), nil
}

func (s *FS) Put(ctx context.Context, ws string, r io.Reader) (Info, error) {
	if err := checkWS(ws); err != nil {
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
	info := Info{SHA256: hex.EncodeToString(h.Sum(nil)), Size: n}
	final := filepath.Join(wsDir, info.SHA256[:2], info.SHA256[2:])
	if _, err := os.Lstat(final); err == nil {
		os.Remove(tmp) // already stored: dedupe
		done = true
		// The Put that stored it may not have synced its rename yet.
		return info, syncDir(filepath.Dir(final))
	}
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	shard := filepath.Dir(final)
	if err := mkdirSynced(shard); err != nil {
		return Info{}, err
	}
	if err := os.Rename(tmp, final); err != nil {
		return Info{}, err
	}
	done = true
	return info, syncDir(shard)
}

func (s *FS) Get(_ context.Context, ws, sum string) (io.ReadCloser, Info, error) {
	p, err := s.path(ws, sum)
	if err != nil {
		return nil, Info{}, err
	}
	f, err := os.Open(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, Info{}, ErrNotFound
	}
	if err != nil {
		return nil, Info{}, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, Info{}, err
	}
	// The *os.File is an io.ReadSeeker too (for http.ServeContent).
	return f, Info{SHA256: sum, Size: st.Size()}, nil
}

func (s *FS) Delete(_ context.Context, ws, sum string) error {
	p, err := s.path(ws, sum)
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

func (s *FS) Exists(_ context.Context, ws, sum string) (bool, error) {
	p, err := s.path(ws, sum)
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

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
