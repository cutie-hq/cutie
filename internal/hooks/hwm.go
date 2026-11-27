package hooks

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The high-water mark sidecar (<workspace db>.hooks) records, per hook,
// the seq and timestamp of the last cursor persisted. The cursor itself
// lives in the workspace DB and rewinds with it on a restore; the sidecar
// is a separate file a restore of the .db leaves alone, so a deliverer
// compares it with the log on every open and catches the rewind (receivers
// dedupe on seq, so reused seqs would be dropped silently). It doubles as
// the startup index: a workspace with a sidecar has hooks.

// SidecarSuffix is appended to a workspace's database path.
const SidecarSuffix = ".hooks"

type mark struct {
	Seq uint64    `json:"seq"`
	TS  time.Time `json:"ts,omitzero"`
}

type sidecar struct {
	Hooks map[string]mark `json:"hooks"`
}

// hwmFiles serialises read-modify-write of each sidecar file.
type hwmFiles struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func (f *hwmFiles) lock(path string) func() {
	f.mu.Lock()
	if f.locks == nil {
		f.locks = map[string]*sync.Mutex{}
	}
	l := f.locks[path]
	if l == nil {
		l = &sync.Mutex{}
		f.locks[path] = l
	}
	f.mu.Unlock()
	l.Lock()
	return l.Unlock
}

func readSidecar(path string) (sidecar, error) {
	sc := sidecar{Hooks: map[string]mark{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return sc, nil
	}
	if err != nil {
		return sc, err
	}
	if err := json.Unmarshal(b, &sc); err != nil {
		return sidecar{Hooks: map[string]mark{}}, err
	}
	if sc.Hooks == nil {
		sc.Hooks = map[string]mark{}
	}
	return sc, nil
}

// get returns hook id's mark, if recorded.
func (f *hwmFiles) get(path, id string) (mark, bool, error) {
	unlock := f.lock(path)
	defer unlock()
	sc, err := readSidecar(path)
	m, ok := sc.Hooks[id]
	return m, ok, err
}

// set records (m nil: forgets) hook id's mark. The file is replaced
// atomically and synced; it is removed once no hook is left.
func (f *hwmFiles) set(path, id string, m *mark) error {
	unlock := f.lock(path)
	defer unlock()
	sc, err := readSidecar(path)
	if err != nil && m == nil {
		return err
	}
	if m == nil {
		if _, ok := sc.Hooks[id]; !ok {
			return nil
		}
		delete(sc.Hooks, id)
	} else {
		sc.Hooks[id] = *m
	}
	if len(sc.Hooks) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	b, _ := json.Marshal(sc)
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

// Pending lists the workspace ids in dir (the server's tenants directory)
// that have a sidecar: the ones whose hooks may have a backlog to deliver
// at startup.
func Pending(dir string) []string {
	ms, _ := filepath.Glob(filepath.Join(dir, "*.db"+SidecarSuffix))
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		out = append(out, strings.TrimSuffix(filepath.Base(m), ".db"+SidecarSuffix))
	}
	return out
}
