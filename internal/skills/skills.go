// Package skills installs the agent skills embedded in qt as files the user
// owns. An installed SKILL.md carries a stamp in its frontmatter `metadata`
// map (the Agent Skills spec's slot for tool-specific keys):
//
//	metadata:
//	  qt_skill_version: v1.2.3
//	  qt_skill_hash: sha256:…
//	  qt_skill_files: helper.md scripts/x.sh   # only when there are helpers
//
// The hash covers the files as written (SKILL.md without the stamp, plus the
// listed helpers). Recomputing it over the installed files detects local
// edits; comparing it with the embedded skill's hash detects upstream
// changes. Edited skills are never overwritten without force.
package skills

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const skillFile = "SKILL.md"

// Stamp keys, nested under the frontmatter `metadata` map.
const (
	keyVersion = "qt_skill_version"
	keyHash    = "qt_skill_hash"
	keyFiles   = "qt_skill_files"
)

// Skill is one embedded skill.
type Skill struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Files       []string `json:"files"` // slash paths relative to the skill dir, sorted; SKILL.md first
}

// List returns the skills in src: every top-level directory with a SKILL.md.
func List(src fs.FS) ([]Skill, error) {
	ents, err := fs.ReadDir(src, ".")
	if err != nil {
		return nil, err
	}
	var out []Skill
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		s, err := Get(src, e.Name())
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

// Get returns one embedded skill by name.
func Get(src fs.FS, name string) (Skill, error) {
	if !fs.ValidPath(name) || strings.Contains(name, "/") || name == "." {
		return Skill{}, fmt.Errorf("invalid skill name %q", name)
	}
	md, err := fs.ReadFile(src, path.Join(name, skillFile))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Skill{}, notFound(name)
		}
		return Skill{}, err
	}
	fm := frontmatter(md)
	s := Skill{Name: fm["name"], Description: fm["description"]}
	if s.Name == "" {
		s.Name = name
	}
	err = fs.WalkDir(src, name, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		s.Files = append(s.Files, strings.TrimPrefix(p, name+"/"))
		return nil
	})
	if err != nil {
		return Skill{}, err
	}
	sortFiles(s.Files)
	return s, nil
}

// notFound is the error for an unknown skill; errors.Is(err, fs.ErrNotExist).
type notFound string

func (n notFound) Error() string {
	return fmt.Sprintf("no skill named %q (see qt skill list)", string(n))
}
func (notFound) Unwrap() error { return fs.ErrNotExist }

// sortFiles orders paths with SKILL.md first, then lexically.
func sortFiles(files []string) {
	slices.SortFunc(files, func(a, b string) int {
		switch {
		case a == b:
			return 0
		case a == skillFile:
			return -1
		case b == skillFile:
			return 1
		}
		return strings.Compare(a, b)
	})
}

// upstream reads every file of an embedded skill.
func upstream(src fs.FS, name string) (Skill, map[string][]byte, error) {
	s, err := Get(src, name)
	if err != nil {
		return s, nil, err
	}
	files := make(map[string][]byte, len(s.Files))
	for _, f := range s.Files {
		b, err := fs.ReadFile(src, path.Join(name, f))
		if err != nil {
			return s, nil, err
		}
		files[f] = b
	}
	return s, files, nil
}

// contentHash hashes a set of files, independent of map order.
func contentHash(files map[string][]byte) string {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sortFiles(paths)
	h := sha256.New()
	var n [8]byte
	for _, p := range paths {
		h.Write([]byte(p))
		h.Write([]byte{0})
		binary.BigEndian.PutUint64(n[:], uint64(len(files[p])))
		h.Write(n[:])
		h.Write(files[p])
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// State is an installed skill's condition relative to the embedded copy.
type State struct {
	Installed bool   `json:"installed"`
	Managed   bool   `json:"managed,omitempty"`  // carries a qt stamp
	Modified  bool   `json:"modified,omitempty"` // edited since install (or unmanaged)
	Outdated  bool   `json:"outdated,omitempty"` // upstream differs from what was installed
	Version   string `json:"version,omitempty"`  // qt version that installed it
	files     []string
}

func (s State) String() string {
	switch {
	case !s.Installed:
		return "-"
	case !s.Managed:
		return "unmanaged"
	case s.Modified && s.Outdated:
		return "modified, outdated"
	case s.Modified:
		return "modified"
	case s.Outdated:
		return "outdated"
	}
	return "installed"
}

// Status inspects dir/<name> against the embedded skill.
func Status(src fs.FS, dir, name string) (State, error) {
	_, up, err := upstream(src, name)
	if err != nil {
		return State{}, err
	}
	return status(dir, name, contentHash(up))
}

func status(dir, name, upHash string) (State, error) {
	md, err := os.ReadFile(filepath.Join(dir, name, skillFile))
	if errors.Is(err, fs.ErrNotExist) {
		return State{}, nil
	}
	if err != nil {
		return State{}, err
	}
	st := State{Installed: true}
	body, stamp := unstamp(md)
	if stamp[keyHash] == "" {
		st.Modified = true
		return st, nil
	}
	st.Managed = true
	st.Version = stamp[keyVersion]
	st.files = []string{skillFile}
	for _, f := range strings.Fields(stamp[keyFiles]) {
		// The stamp is user-editable (and committed); never let it point
		// outside the skill directory.
		if !fs.ValidPath(f) || f == skillFile {
			st.Modified = true
			continue
		}
		st.files = append(st.files, f)
	}
	installed := map[string][]byte{skillFile: body}
	for _, f := range st.files[1:] {
		b, err := os.ReadFile(filepath.Join(dir, name, filepath.FromSlash(f)))
		if errors.Is(err, fs.ErrNotExist) {
			st.Modified = true // a deleted helper is an edit
			continue
		}
		if err != nil {
			return st, err
		}
		installed[f] = b
	}
	if !st.Modified {
		st.Modified = contentHash(installed) != stamp[keyHash]
	}
	st.Outdated = stamp[keyHash] != upHash
	return st, nil
}

// Action is what Install did.
type Action string

const (
	Installed   Action = "installed"   // fresh install
	Updated     Action = "updated"     // unmodified install brought up to date
	Unchanged   Action = "unchanged"   // already current
	Kept        Action = "kept"        // has local edits, nothing new upstream
	Overwritten Action = "overwritten" // local edits replaced (force)
	Skipped     Action = "skipped"     // local edits kept (no force)
)

// Install writes the embedded skill to dir/<name>, stamping SKILL.md with
// version. Local edits are kept: an edited skill with nothing new upstream is
// Kept, and one with upstream changes (or an unmanaged SKILL.md) is Skipped,
// unless force is set.
func Install(src fs.FS, dir, name, version string, force bool) (Action, error) {
	s, up, err := upstream(src, name)
	if err != nil {
		return "", err
	}
	hash := contentHash(up)
	st, err := status(dir, name, hash)
	if err != nil {
		return "", err
	}
	act := Installed
	switch {
	case !st.Installed:
	case st.Modified && !force && st.Managed && !st.Outdated:
		return Kept, nil
	case st.Modified && !force:
		return Skipped, nil
	case st.Modified:
		act = Overwritten
	case !st.Outdated:
		return Unchanged, nil
	default:
		act = Updated
	}
	stamp := map[string]string{keyVersion: version, keyHash: hash}
	if len(s.Files) > 1 {
		stamp[keyFiles] = strings.Join(s.Files[1:], " ")
	}
	md, err := addStamp(up[skillFile], stamp)
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	for _, f := range s.Files {
		b := up[f]
		if f == skillFile {
			b = md
		}
		p := filepath.Join(dir, name, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			return "", err
		}
	}
	return act, nil
}

// MarkMerged records that a customised skill has been merged with the current
// upstream by hand: it moves the stamp to the embedded version and hash and
// leaves the content alone. Afterwards the skill reads as modified (it still
// differs from upstream) but not outdated, until upstream changes again.
func MarkMerged(src fs.FS, dir, name, version string) error {
	s, up, err := upstream(src, name)
	if err != nil {
		return err
	}
	p := filepath.Join(dir, name, skillFile)
	md, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s is not installed in %s", name, dir)
	}
	if err != nil {
		return err
	}
	body, _ := unstamp(md)
	stamp := map[string]string{keyVersion: version, keyHash: contentHash(up)}
	if len(s.Files) > 1 {
		stamp[keyFiles] = strings.Join(s.Files[1:], " ")
	}
	out, err := addStamp(body, stamp)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return os.WriteFile(p, out, 0o644)
}

// Diff returns a unified diff from the installed copy (stamp removed) to the
// embedded one: exactly what `Install(force)` would change. Empty when they
// match or the skill isn't installed.
func Diff(src fs.FS, dir, name string) (string, error) {
	s, up, err := upstream(src, name)
	if err != nil {
		return "", err
	}
	st, err := status(dir, name, contentHash(up))
	if err != nil || !st.Installed {
		return "", err
	}
	paths := slices.Clone(s.Files)
	for _, f := range st.files {
		if _, ok := up[f]; !ok {
			paths = append(paths, f)
		}
	}
	var out strings.Builder
	for _, f := range paths {
		local, err := os.ReadFile(filepath.Join(dir, name, filepath.FromSlash(f)))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if f == skillFile {
			local, _ = unstamp(local)
		}
		remote, inUpstream := up[f]
		if !inUpstream && local == nil {
			continue
		}
		a, b := "installed/"+name+"/"+f, "upstream/"+name+"/"+f
		if !inUpstream {
			// Removed upstream; Install leaves it in place.
			b = "/dev/null"
		}
		out.WriteString(unified(a, b, string(local), string(remote)))
	}
	return out.String(), nil
}

// --- frontmatter -----------------------------------------------------------

// fmBounds returns the line indexes of the opening and closing `---`.
func fmBounds(lines []string) (int, int, bool) {
	if len(lines) == 0 || strings.TrimRight(lines[0], "\r") != "---" {
		return 0, 0, false
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], "\r") == "---" {
			return 0, i, true
		}
	}
	return 0, 0, false
}

// frontmatter parses top-level `key: value` scalars (enough for name and
// description; nested maps and block scalars are skipped).
func frontmatter(md []byte) map[string]string {
	lines := strings.Split(string(md), "\n")
	out := map[string]string{}
	_, end, ok := fmBounds(lines)
	if !ok {
		return out
	}
	for _, l := range lines[1:end] {
		if l == "" || l[0] == ' ' || l[0] == '\t' || l[0] == '#' {
			continue
		}
		k, v, ok := strings.Cut(strings.TrimRight(l, "\r"), ":")
		if !ok {
			continue
		}
		out[strings.TrimSpace(k)] = unquote(strings.TrimSpace(v))
	}
	return out
}

func unquote(v string) string {
	if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
		return v[1 : len(v)-1]
	}
	return v
}

func isStampKey(l string) (string, string, bool) {
	t := strings.TrimSpace(l)
	for _, k := range []string{keyVersion, keyHash, keyFiles} {
		if v, ok := strings.CutPrefix(t, k+":"); ok && l != t { // indented: inside metadata
			return k, strings.TrimSpace(v), true
		}
	}
	return "", "", false
}

// addStamp inserts the stamp keys under `metadata:`, creating the map just
// before the closing `---` when the skill has none.
func addStamp(md []byte, stamp map[string]string) ([]byte, error) {
	lines := strings.Split(string(md), "\n")
	_, end, ok := fmBounds(lines)
	if !ok {
		return nil, errors.New("SKILL.md has no frontmatter")
	}
	var kv []string
	for _, k := range []string{keyVersion, keyHash, keyFiles} {
		if v, ok := stamp[k]; ok {
			kv = append(kv, "  "+k+": "+v)
		}
	}
	at := -1
	for i := 1; i < end; i++ {
		if strings.TrimRight(lines[i], "\r") == "metadata:" {
			at = i + 1
			break
		}
	}
	if at < 0 {
		kv = append([]string{"metadata:"}, kv...)
		at = end
	}
	out := slices.Concat(lines[:at], kv, lines[at:])
	return []byte(strings.Join(out, "\n")), nil
}

// unstamp removes the stamp (and a `metadata:` line left empty by it),
// returning the original content and the stamp values.
func unstamp(md []byte) ([]byte, map[string]string) {
	stamp := map[string]string{}
	lines := strings.Split(string(md), "\n")
	_, end, ok := fmBounds(lines)
	if !ok {
		return md, stamp
	}
	out := make([]string, 0, len(lines))
	meta := -1 // index in out of the `metadata:` line
	inMeta := false
	for i, l := range lines {
		if i > 0 && i < end {
			switch k, v, isKey := isStampKey(l); {
			case strings.TrimRight(l, "\r") == "metadata:":
				meta, inMeta = len(out), true
			case isKey && inMeta:
				stamp[k] = v
				continue
			case l != "" && l[0] != ' ' && l[0] != '\t':
				inMeta = false
			}
		}
		out = append(out, l)
	}
	if meta >= 0 && len(stamp) > 0 {
		next := ""
		if meta+1 < len(out) {
			next = out[meta+1]
		}
		if next == "" || (next[0] != ' ' && next[0] != '\t') {
			out = slices.Delete(out, meta, meta+1)
		}
	}
	return []byte(strings.Join(out, "\n")), stamp
}
