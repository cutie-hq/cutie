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
	"bytes"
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
	"strconv"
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

// contentHash hashes a set of files, independent of map order. Line endings
// are normalised so a CRLF checkout (core.autocrlf) doesn't read as an edit.
func contentHash(files map[string][]byte) string {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sortFiles(paths)
	h := sha256.New()
	var n [8]byte
	for _, p := range paths {
		b := lf(files[p])
		h.Write([]byte(p))
		h.Write([]byte{0})
		binary.BigEndian.PutUint64(n[:], uint64(len(b)))
		h.Write(n[:])
		h.Write(b)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func lf(b []byte) []byte { return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")) }

// State is an installed skill's condition relative to the embedded copy.
type State struct {
	Installed bool     `json:"installed"`
	Managed   bool     `json:"managed,omitempty"`   // carries a qt stamp
	Modified  bool     `json:"modified,omitempty"`  // edited since install (or unmanaged)
	Outdated  bool     `json:"outdated,omitempty"`  // upstream differs from what was installed
	Newer     bool     `json:"newer,omitempty"`     // installed by a newer qt than this one
	Conflicts []string `json:"conflicts,omitempty"` // upstream files that would replace untracked local ones
	Version   string   `json:"version,omitempty"`   // qt version that installed it
	files     []string // SKILL.md + helpers recorded in the stamp
}

func (s State) String() string {
	switch {
	case !s.Installed && len(s.Conflicts) > 0:
		return "conflict"
	case !s.Installed:
		return "-"
	case !s.Managed:
		return "unmanaged"
	case s.Newer:
		return "newer"
	case s.Modified && s.Outdated:
		return "modified, outdated"
	case s.Modified:
		return "modified"
	case s.Outdated:
		return "outdated"
	}
	return "installed"
}

// Status inspects dir/<name> against the embedded skill. version is the
// running qt's, used to spot installs made by a newer qt.
func Status(src fs.FS, dir, name, version string) (State, error) {
	_, up, err := upstream(src, name)
	if err != nil {
		return State{}, err
	}
	root, err := openSkill(dir, name, false)
	if err != nil || root == nil {
		return State{}, err
	}
	defer root.Close()
	return status(rootGetter(root), up, version)
}

// Check is Status for a skill held in memory (path → content), e.g. files an
// agent sent over MCP. Missing paths count as missing files.
func Check(src fs.FS, name, version string, local map[string][]byte) (State, error) {
	_, up, err := upstream(src, name)
	if err != nil {
		return State{}, err
	}
	return status(func(f string) ([]byte, error) { return local[f], nil }, up, version)
}

// Hash is the content hash of the embedded skill: what a current install's
// qt_skill_hash stamp holds.
func Hash(src fs.FS, name string) (string, error) {
	_, up, err := upstream(src, name)
	if err != nil {
		return "", err
	}
	return contentHash(up), nil
}

// getter reads one file of an installed skill; a missing file is (nil, nil).
type getter func(path string) ([]byte, error)

func rootGetter(root *os.Root) getter {
	return func(f string) ([]byte, error) { return readLocal(root, f) }
}

// openSkill opens dir/<name> as an os.Root, so no read or write (even via a
// symlink or a doctored stamp) can leave the skill directory. With create
// false, a missing directory returns (nil, nil).
func openSkill(dir, name string, create bool) (*os.Root, error) {
	p := filepath.Join(dir, name)
	if create {
		if err := os.MkdirAll(p, 0o755); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(p)
	if !create && errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return root, err
}

// readLocal reads a skill file through root; a missing file is (nil, nil).
func readLocal(root *os.Root, f string) ([]byte, error) {
	b, err := root.ReadFile(f)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

func status(get getter, up map[string][]byte, version string) (State, error) {
	var st State
	md, err := get(skillFile)
	if err != nil {
		return st, err
	}
	tracked := map[string]bool{}
	if md != nil {
		st.Installed = true
		if err := st.check(get, md, version, contentHash(up), tracked); err != nil {
			return st, err
		}
	}
	// Upstream files the stamp doesn't cover would be written over whatever
	// is there; flag any that exist and differ (e.g. a user-added file at a
	// path a newer qt now ships).
	for f, want := range up {
		if f == skillFile || tracked[f] {
			continue
		}
		have, err := get(f)
		if err != nil {
			return st, err
		}
		if have != nil && !bytes.Equal(lf(have), lf(want)) {
			st.Conflicts = append(st.Conflicts, f)
		}
	}
	sortFiles(st.Conflicts)
	if st.Installed && len(st.Conflicts) > 0 {
		st.Modified = true
	}
	return st, nil
}

// check fills in the stamp-derived fields for an installed SKILL.md.
func (st *State) check(get getter, md []byte, version, upHash string, tracked map[string]bool) error {
	body, stamp := unstamp(md)
	if stamp[keyHash] == "" {
		st.Modified = true
		return nil
	}
	st.Managed = true
	st.Version = stamp[keyVersion]
	st.Newer = newerVersion(st.Version, version)
	st.files = []string{skillFile}
	for _, f := range strings.Fields(stamp[keyFiles]) {
		// The stamp is user-editable (and committed); only plain relative
		// paths count. os.Root also blocks symlink escapes.
		if !fs.ValidPath(f) || f == skillFile {
			st.Modified = true
			continue
		}
		st.files = append(st.files, f)
		tracked[f] = true
	}
	installed := map[string][]byte{skillFile: body}
	for _, f := range st.files[1:] {
		b, err := get(f)
		if err != nil || b == nil {
			// Deleted, unreadable, or a symlink out of the skill dir
			// (refused by os.Root): any of those is a local edit.
			st.Modified = true
			continue
		}
		installed[f] = b
	}
	if !st.Modified {
		st.Modified = contentHash(installed) != stamp[keyHash]
	}
	st.Outdated = stamp[keyHash] != upHash
	return nil
}

// newerVersion reports whether installed is a strictly newer release than
// running. Releases are semver (vX.Y.Z) or CalVer (YYYY.MM.DD.N); build
// metadata (+sha) and prerelease suffixes are ignored. Unparseable versions
// (e.g. "dev") never count as newer.
func newerVersion(installed, running string) bool {
	a, okA := semver(installed)
	b, okB := semver(running)
	return okA && okB && slices.Compare(a[:], b[:]) > 0
}

// semver parses three (semver) or four (CalVer) dot-separated numbers into a
// fixed array, padding a missing fourth with 0. A CalVer year sorts above any
// semver major, so moving from semver to CalVer reads as an upgrade.
func semver(v string) ([4]int, bool) {
	var out [4]int
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 && len(parts) != 4 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// Action is what Install did.
type Action string

const (
	Installed   Action = "installed"   // fresh install
	Updated     Action = "updated"     // unmodified install brought up to date
	Unchanged   Action = "unchanged"   // already current
	Kept        Action = "kept"        // has local edits, nothing new upstream
	Newer       Action = "newer"       // installed by a newer qt; left alone
	Overwritten Action = "overwritten" // local edits replaced (force)
	Skipped     Action = "skipped"     // local edits would be lost (no force)
)

// Install writes the embedded skill to dir/<name>, stamping SKILL.md with
// version. Without force it never loses local work: an edited skill with
// nothing new upstream is Kept, one installed by a newer qt is left as Newer,
// and anything that would overwrite edits (an edited skill with upstream
// changes, an unmanaged SKILL.md, an untracked file at an upstream path) is
// Skipped.
func Install(src fs.FS, dir, name, version string, force bool) (Action, error) {
	s, up, err := upstream(src, name)
	if err != nil {
		return "", err
	}
	root, err := openSkill(dir, name, true)
	if err != nil {
		return "", err
	}
	defer root.Close()
	st, err := status(rootGetter(root), up, version)
	if err != nil {
		return "", err
	}
	act := Installed
	switch {
	case force && (st.Modified || len(st.Conflicts) > 0):
		act = Overwritten
	case force && !st.Installed:
	case force && !st.Newer && !st.Outdated:
		return Unchanged, nil
	case force:
		act = Updated
	case st.Newer:
		return Newer, nil
	case len(st.Conflicts) > 0:
		return Skipped, nil
	case !st.Installed:
	case st.Modified && st.Managed && !st.Outdated:
		return Kept, nil
	case st.Modified:
		return Skipped, nil
	case !st.Outdated:
		return Unchanged, nil
	default:
		act = Updated
	}
	out, err := render(s, up, version)
	if err != nil {
		return "", err
	}
	// Helpers first, SKILL.md (and its new stamp) last: a failed write leaves
	// the old stamp, so the skill reads as modified rather than current.
	for _, f := range s.Files[1:] {
		if err := writeLocal(root, f, out[f]); err != nil {
			return "", err
		}
	}
	if err := writeLocal(root, skillFile, out[skillFile]); err != nil {
		return "", err
	}
	return act, nil
}

// Render returns the files Install writes for a fresh install, SKILL.md
// stamped with version: the one rendering the CLI, MCP and HTTP all share.
func Render(src fs.FS, name, version string) (map[string][]byte, error) {
	s, up, err := upstream(src, name)
	if err != nil {
		return nil, err
	}
	return render(s, up, version)
}

func render(s Skill, up map[string][]byte, version string) (map[string][]byte, error) {
	md, err := addStamp(up[skillFile], stampFor(s, up, version))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.Name, err)
	}
	out := make(map[string][]byte, len(up))
	for f, b := range up {
		out[f] = b
	}
	out[skillFile] = md
	return out, nil
}

func stampFor(s Skill, up map[string][]byte, version string) map[string]string {
	stamp := map[string]string{keyVersion: version, keyHash: contentHash(up)}
	if len(s.Files) > 1 {
		stamp[keyFiles] = strings.Join(s.Files[1:], " ")
	}
	return stamp
}

func writeLocal(root *os.Root, f string, b []byte) error {
	if d := path.Dir(f); d != "." {
		if err := root.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return root.WriteFile(f, b, 0o644)
}

// MarkMerged records that a customised skill has been merged with the current
// upstream by hand: it moves the stamp to the embedded version and hash and
// leaves the content alone. Helpers upstream added since the last stamp, and
// missing locally, are written (they can't hold edits); their paths are
// returned. Afterwards the skill reads as modified (it still differs from
// upstream) but not outdated, until upstream changes again.
func MarkMerged(src fs.FS, dir, name, version string) ([]string, error) {
	s, up, err := upstream(src, name)
	if err != nil {
		return nil, err
	}
	root, err := openSkill(dir, name, false)
	if err != nil {
		return nil, err
	}
	var md []byte
	if root != nil {
		defer root.Close()
		md, err = readLocal(root, skillFile)
		if err != nil {
			return nil, err
		}
	}
	if md == nil {
		return nil, fmt.Errorf("%s is not installed in %s", name, dir)
	}
	body, old := unstamp(md)
	known := map[string]bool{}
	for _, f := range strings.Fields(old[keyFiles]) {
		known[f] = true
	}
	var added []string
	for _, f := range s.Files[1:] {
		if known[f] {
			continue // deleted on purpose if it's missing: leave it
		}
		have, err := readLocal(root, f)
		if err != nil {
			return nil, err
		}
		if have == nil {
			if err := writeLocal(root, f, up[f]); err != nil {
				return nil, err
			}
			added = append(added, f)
		}
	}
	out, err := addStamp(body, stampFor(s, up, version))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return added, root.WriteFile(skillFile, out, 0o644)
}

// Diff returns a unified diff from the installed copy (stamp removed) to the
// embedded one: what `Install(force)` would change, plus files upstream
// dropped (shown against /dev/null; Install leaves them in place). Empty when
// they match or the skill isn't installed.
func Diff(src fs.FS, dir, name string) (string, error) {
	s, up, err := upstream(src, name)
	if err != nil {
		return "", err
	}
	root, err := openSkill(dir, name, false)
	if err != nil || root == nil {
		return "", err
	}
	defer root.Close()
	st, err := status(rootGetter(root), up, "")
	if err != nil {
		return "", err
	}
	var paths []string
	switch {
	case st.Installed:
		paths = slices.Clone(s.Files)
	case len(st.Conflicts) > 0:
		// No SKILL.md yet, but install --force would replace these files.
		paths = slices.Clone(st.Conflicts)
	default:
		return "", nil
	}
	for _, f := range st.files {
		if _, ok := up[f]; !ok {
			paths = append(paths, f)
		}
	}
	var out strings.Builder
	for _, f := range paths {
		local, err := readLocal(root, f)
		if err != nil {
			continue // unreadable or outside the skill dir: not shown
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
			b = "/dev/null"
		}
		out.WriteString(unified(a, b, string(lf(local)), string(lf(remote))))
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

// isMetadataLine matches the top-level `metadata:` key opening a block map,
// allowing trailing spaces and a `# comment`.
func isMetadataLine(l string) bool {
	rest, ok := strings.CutPrefix(l, "metadata:")
	if !ok {
		return false
	}
	rest = strings.TrimSpace(rest)
	return rest == "" || strings.HasPrefix(rest, "#")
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
		if isMetadataLine(lines[i]) {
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
			case isMetadataLine(l):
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
