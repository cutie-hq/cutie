package skills

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	embedded "github.com/brendanstennett/quick-ticket/skills"
)

const demoMD = `---
name: demo
description: A demo skill.
---

# Demo

Line one.
Line two.
`

func demoFS(md, helper string) fstest.MapFS {
	m := fstest.MapFS{
		"demo/SKILL.md": {Data: []byte(md)},
		"embed.go":      {Data: []byte("package skills\n")}, // non-dir entries are ignored
	}
	if helper != "" {
		m["demo/ref/helper.md"] = &fstest.MapFile{Data: []byte(helper)}
	}
	return m
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func install(t *testing.T, src fstest.MapFS, dir string, force bool) Action {
	t.Helper()
	a, err := Install(src, dir, "demo", "v1", force)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func state(t *testing.T, src fstest.MapFS, dir string) State {
	t.Helper()
	st, err := Status(src, dir, "demo", "")
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestList(t *testing.T) {
	got, err := List(demoFS(demoMD, "h\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "demo" || got[0].Description != "A demo skill." {
		t.Fatalf("List = %+v", got)
	}
	if want := []string{"SKILL.md", "ref/helper.md"}; strings.Join(got[0].Files, ",") != strings.Join(want, ",") {
		t.Fatalf("Files = %v, want %v", got[0].Files, want)
	}
	if _, err := Get(demoFS(demoMD, ""), "nope"); err == nil {
		t.Fatal("Get(nope) succeeded")
	}
	if _, err := Get(demoFS(demoMD, ""), "../x"); err == nil {
		t.Fatal("Get(../x) succeeded")
	}
}

func TestInstallLifecycle(t *testing.T) {
	dir := t.TempDir()
	v1 := demoFS(demoMD, "helper v1\n")

	if st := state(t, v1, dir); st.Installed || st.String() != "-" {
		t.Fatalf("before install: %+v", st)
	}
	if a := install(t, v1, dir, false); a != Installed {
		t.Fatalf("first install = %s", a)
	}
	md := read(t, filepath.Join(dir, "demo", "SKILL.md"))
	for _, want := range []string{"metadata:\n  qt_skill_version: v1\n  qt_skill_hash: sha256:", "  qt_skill_files: ref/helper.md\n---\n"} {
		if !strings.Contains(md, want) {
			t.Fatalf("stamp missing %q in:\n%s", want, md)
		}
	}
	if got := read(t, filepath.Join(dir, "demo", "ref", "helper.md")); got != "helper v1\n" {
		t.Fatalf("helper = %q", got)
	}
	if st := state(t, v1, dir); st.String() != "installed" || st.Version != "v1" {
		t.Fatalf("after install: %+v", st)
	}
	if a := install(t, v1, dir, false); a != Unchanged {
		t.Fatalf("reinstall = %s", a)
	}
	if a := install(t, v1, dir, true); a != Unchanged {
		t.Fatalf("forced reinstall of a clean skill = %s, want unchanged", a)
	}

	// Upstream changes; the untouched install is outdated and updates in place.
	v2 := demoFS(strings.Replace(demoMD, "Line two.", "Line two, revised.", 1), "helper v1\n")
	if st := state(t, v2, dir); st.String() != "outdated" {
		t.Fatalf("after upstream change: %s", st)
	}
	d, err := Diff(v2, dir, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(d, "-Line two.\n+Line two, revised.\n") || strings.Contains(d, "qt_skill") {
		t.Fatalf("diff:\n%s", d)
	}
	if a := install(t, v2, dir, false); a != Updated {
		t.Fatalf("update = %s", a)
	}
	if st := state(t, v2, dir); st.String() != "installed" {
		t.Fatalf("after update: %s", st)
	}
	if d, _ := Diff(v2, dir, "demo"); d != "" {
		t.Fatalf("diff after update:\n%s", d)
	}
}

func TestRefuseModified(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(dir string) error
	}{
		{"edit SKILL.md", func(dir string) error {
			p := filepath.Join(dir, "demo", "SKILL.md")
			b, _ := os.ReadFile(p)
			return os.WriteFile(p, []byte(strings.Replace(string(b), "Line one.", "Our rule.", 1)), 0o644)
		}},
		{"edit helper", func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "demo", "ref", "helper.md"), []byte("ours\n"), 0o644)
		}},
		{"delete helper", func(dir string) error {
			return os.Remove(filepath.Join(dir, "demo", "ref", "helper.md"))
		}},
		{"strip stamp", func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "demo", "SKILL.md"), []byte(demoMD), 0o644)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			v1 := demoFS(demoMD, "helper v1\n")
			install(t, v1, dir, false)
			if err := tc.edit(dir); err != nil {
				t.Fatal(err)
			}
			if st := state(t, v1, dir); !st.Modified {
				t.Fatalf("not detected as modified: %+v", st)
			}
			v2 := demoFS(demoMD+"New upstream line.\n", "helper v1\n")
			before := read(t, filepath.Join(dir, "demo", "SKILL.md"))
			if a := install(t, v2, dir, false); a != Skipped {
				t.Fatalf("install over edit = %s", a)
			}
			if after := read(t, filepath.Join(dir, "demo", "SKILL.md")); after != before {
				t.Fatal("skipped install changed SKILL.md")
			}
			if a := install(t, v2, dir, true); a != Overwritten {
				t.Fatalf("force = %s", a)
			}
			if st := state(t, v2, dir); st.String() != "installed" {
				t.Fatalf("after force: %+v", st)
			}
		})
	}
}

func TestCustomisedSkillLifecycle(t *testing.T) {
	dir := t.TempDir()
	v1 := demoFS(demoMD, "")
	install(t, v1, dir, false)
	p := filepath.Join(dir, "demo", "SKILL.md")
	edit := func(old, new string) {
		t.Helper()
		b := read(t, p)
		if !strings.Contains(b, old) {
			t.Fatalf("%q not in SKILL.md", old)
		}
		if err := os.WriteFile(p, []byte(strings.Replace(b, old, new, 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	edit("Line one.", "Our rule.")

	// Edited, nothing new upstream: kept, not an error.
	if st := state(t, v1, dir); st.String() != "modified" {
		t.Fatalf("after edit: %s", st)
	}
	if a := install(t, v1, dir, false); a != Kept {
		t.Fatalf("install over current edit = %s", a)
	}

	// Upstream changes: skipped; merge by hand, then mark merged.
	v2 := demoFS(strings.Replace(demoMD, "Line two.", "Line 2.", 1), "")
	if a := install(t, v2, dir, false); a != Skipped {
		t.Fatalf("install over edit with upstream change = %s", a)
	}
	edit("Line two.", "Line 2.")
	if _, err := MarkMerged(v2, dir, "demo", "v2"); err != nil {
		t.Fatal(err)
	}
	st := state(t, v2, dir)
	if st.String() != "modified" || st.Version != "v2" {
		t.Fatalf("after merge: %+v", st)
	}
	if got := read(t, p); !strings.Contains(got, "Our rule.\nLine 2.\n") {
		t.Fatalf("MarkMerged changed content:\n%s", got)
	}
	if a := install(t, v2, dir, false); a != Kept {
		t.Fatalf("install after merge = %s", a)
	}
	// The next upstream change is detected again.
	v3 := demoFS(strings.Replace(demoMD, "Line two.", "Line 2.", 1)+"More.\n", "")
	if st := state(t, v3, dir); st.String() != "modified, outdated" {
		t.Fatalf("after next upstream change: %s", st)
	}
	if _, err := MarkMerged(v3, t.TempDir(), "demo", "v3"); err == nil {
		t.Fatal("MarkMerged on a missing install succeeded")
	}
}

func TestStampFilesStayInsideSkillDir(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(secret, []byte("TOP-SECRET\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	v1 := demoFS(demoMD, "")
	install(t, v1, dir, false)
	p := filepath.Join(dir, "demo", "SKILL.md")
	b := strings.Replace(read(t, p), "---\n\n# Demo", "  qt_skill_files: ../secret.txt\n---\n\n# Demo", 1)
	if err := os.WriteFile(p, []byte(b), 0o644); err != nil {
		t.Fatal(err)
	}
	if st := state(t, v1, dir); !st.Modified {
		t.Fatalf("traversal entry not flagged: %+v", st)
	}
	d, err := Diff(v1, dir, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(d, "SECRET") || strings.Contains(d, "..") {
		t.Fatalf("diff read outside the skill dir:\n%s", d)
	}
}

// Upstream adds a helper at a path where the user already keeps a file.
func TestNewUpstreamFileNeverClobbersLocalFile(t *testing.T) {
	dir := t.TempDir()
	install(t, demoFS(demoMD, ""), dir, false)
	notes := filepath.Join(dir, "demo", "ref", "helper.md")
	if err := os.MkdirAll(filepath.Dir(notes), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(notes, []byte("OUR NOTES\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	v2 := demoFS(demoMD, "upstream helper\n")
	st := state(t, v2, dir)
	if !st.Modified || strings.Join(st.Conflicts, ",") != "ref/helper.md" {
		t.Fatalf("conflict not reported: %+v", st)
	}
	if a := install(t, v2, dir, false); a != Skipped {
		t.Fatalf("install = %s", a)
	}
	if got := read(t, notes); got != "OUR NOTES\n" {
		t.Fatalf("user file overwritten: %q", got)
	}
	// Same path into an empty dir with no SKILL.md: still refused.
	fresh := t.TempDir()
	if err := os.MkdirAll(filepath.Join(fresh, "demo", "ref"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fresh, "demo", "ref", "helper.md"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st := state(t, v2, fresh); st.String() != "conflict" {
		t.Fatalf("fresh conflict: %s", st)
	}
	if d, err := Diff(v2, fresh, "demo"); err != nil || !strings.Contains(d, "-mine\n+upstream helper\n") {
		t.Fatalf("conflict diff = %q, %v", d, err)
	}
	if a := install(t, v2, fresh, false); a != Skipped {
		t.Fatalf("fresh install over user file = %s", a)
	}
	if a := install(t, v2, fresh, true); a != Overwritten {
		t.Fatalf("forced fresh install over user file = %s, want overwritten", a)
	}
}

func TestMergedDeliversNewUpstreamFiles(t *testing.T) {
	dir := t.TempDir()
	install(t, demoFS(demoMD, ""), dir, false)
	p := filepath.Join(dir, "demo", "SKILL.md")
	if err := os.WriteFile(p, []byte(strings.Replace(read(t, p), "Line one.", "Our rule.", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	v2 := demoFS(demoMD, "new helper\n")
	if a := install(t, v2, dir, false); a != Skipped {
		t.Fatalf("install = %s", a)
	}
	added, err := MarkMerged(v2, dir, "demo", "v2")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(added, ",") != "ref/helper.md" {
		t.Fatalf("added = %v", added)
	}
	if got := read(t, filepath.Join(dir, "demo", "ref", "helper.md")); got != "new helper\n" {
		t.Fatalf("helper = %q", got)
	}
	if st := state(t, v2, dir); st.String() != "modified" {
		t.Fatalf("after merge: %+v", st)
	}
	// A helper the user deleted after it was stamped is not re-added.
	if err := os.Remove(filepath.Join(dir, "demo", "ref", "helper.md")); err != nil {
		t.Fatal(err)
	}
	if added, _ := MarkMerged(v2, dir, "demo", "v2"); len(added) != 0 {
		t.Fatalf("re-added deleted helper: %v", added)
	}
}

func TestCRLFCheckoutIsNotAnEdit(t *testing.T) {
	dir := t.TempDir()
	v1 := demoFS(demoMD, "helper\n")
	install(t, v1, dir, false)
	for _, f := range []string{"SKILL.md", "ref/helper.md"} {
		p := filepath.Join(dir, "demo", filepath.FromSlash(f))
		if err := os.WriteFile(p, []byte(strings.ReplaceAll(read(t, p), "\n", "\r\n")), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if st := state(t, v1, dir); st.String() != "installed" {
		t.Fatalf("CRLF checkout: %+v", st)
	}
	if d, _ := Diff(v1, dir, "demo"); d != "" {
		t.Fatalf("CRLF diff:\n%s", d)
	}
}

func TestSymlinkCannotEscapeSkillDir(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "helper.md"), []byte("TOP-SECRET\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	v1 := demoFS(demoMD, "helper\n")
	install(t, v1, dir, false)
	ref := filepath.Join(dir, "demo", "ref")
	if err := os.RemoveAll(ref); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, ref); err != nil {
		t.Fatal(err)
	}
	if st := state(t, v1, dir); !st.Modified {
		t.Fatalf("symlinked helper not flagged: %+v", st)
	}
	d, err := Diff(v1, dir, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(d, "SECRET") {
		t.Fatalf("diff followed the symlink:\n%s", d)
	}
	// Forcing may fail (os.Root refuses the symlink) but must never write
	// through it.
	_, _ = Install(v1, dir, "demo", "v1", true)
	if got := read(t, filepath.Join(outside, "helper.md")); got != "TOP-SECRET\n" {
		t.Fatalf("force install wrote through the symlink: %q", got)
	}
}

func TestNewerInstallIsLeftAlone(t *testing.T) {
	dir := t.TempDir()
	v2 := demoFS(demoMD+"From v0.3.0.\n", "")
	if _, err := Install(v2, dir, "demo", "v0.3.0", false); err != nil {
		t.Fatal(err)
	}
	v1 := demoFS(demoMD, "")
	st, err := Status(v1, dir, "demo", "v0.2.0")
	if err != nil || st.String() != "newer" {
		t.Fatalf("older qt sees: %+v %v", st, err)
	}
	if a, _ := Install(v1, dir, "demo", "v0.2.0", false); a != Newer {
		t.Fatalf("older install = %s", a)
	}
	if !strings.Contains(read(t, filepath.Join(dir, "demo", "SKILL.md")), "From v0.3.0.") {
		t.Fatal("older qt reverted the skill")
	}
	if a, _ := Install(v1, dir, "demo", "v0.2.0", true); a != Updated {
		t.Fatalf("forced older install = %s, want updated", a)
	}
	// dev builds and git-describe versions: only parseable semver counts.
	for _, tc := range []struct {
		a, b string
		want bool
	}{{"v0.3.0", "v0.2.9", true}, {"v0.3.0-4-gabc", "v0.3.0", false}, {"v1.0.0", "dev", false}, {"dev", "v0.1.0", false},
		// CalVer YYYY.MM.DD.N, with or without +sha.
		{"2026.11.18.2", "2026.11.18.1", true}, {"2026.11.19.1+abc1234", "2026.11.18.9", true},
		{"2026.11.18.1+abc1234", "2026.11.18.1", false}, {"2026.11.18.1", "2026.11.18.2", false},
		{"2026.11.18.1", "v0.9.0", true}, {"v0.9.0", "2026.11.18.1", false}} {
		if got := newerVersion(tc.a, tc.b); got != tc.want {
			t.Errorf("newerVersion(%q, %q) = %v", tc.a, tc.b, got)
		}
	}
}

func TestDiffShowsLocalEditsAndRemovedFiles(t *testing.T) {
	dir := t.TempDir()
	install(t, demoFS(demoMD, "helper v1\n"), dir, false)
	p := filepath.Join(dir, "demo", "SKILL.md")
	b, _ := os.ReadFile(p)
	if err := os.WriteFile(p, []byte(strings.Replace(string(b), "Line one.", "Our rule.", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	// Upstream drops the helper and changes line two.
	v2 := demoFS(strings.Replace(demoMD, "Line two.", "Line 2.", 1), "")
	d, err := Diff(v2, dir, "demo")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"--- installed/demo/SKILL.md\n+++ upstream/demo/SKILL.md\n",
		"-Our rule.\n-Line two.\n+Line one.\n+Line 2.\n",
		"+++ /dev/null\n@@ -1 +0,0 @@\n-helper v1\n",
	} {
		if !strings.Contains(d, want) {
			t.Fatalf("diff missing %q:\n%s", want, d)
		}
	}
	// Force leaves the dropped helper in place: never delete user files.
	install(t, v2, dir, true)
	if _, err := os.Stat(filepath.Join(dir, "demo", "ref", "helper.md")); err != nil {
		t.Fatalf("helper removed: %v", err)
	}
}

func TestStampKeepsExistingMetadata(t *testing.T) {
	md := "---\nname: demo\nmetadata:\n  team: core\ndescription: d\n---\nbody\n"
	st, err := addStamp([]byte(md), map[string]string{keyVersion: "v1", keyHash: "sha256:x"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "metadata:\n  qt_skill_version: v1\n  qt_skill_hash: sha256:x\n  team: core\n"; !strings.Contains(string(st), want) {
		t.Fatalf("stamped:\n%s", st)
	}
	back, stamp := unstamp(st)
	if string(back) != md || stamp[keyHash] != "sha256:x" {
		t.Fatalf("unstamp = %q %v", back, stamp)
	}
	// A comment or trailing space on the metadata line is still the same map.
	for _, line := range []string{"metadata: # notes", "metadata:  "} {
		md := strings.Replace(md, "metadata:", line, 1)
		st, err := addStamp([]byte(md), map[string]string{keyVersion: "v1", keyHash: "sha256:x"})
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(string(st), "metadata:"); n != 1 {
			t.Fatalf("%q: %d metadata keys:\n%s", line, n, st)
		}
		back, stamp := unstamp(st)
		if string(back) != md || stamp[keyHash] != "sha256:x" {
			t.Fatalf("%q: unstamp = %q %v", line, back, stamp)
		}
	}
	if _, err := addStamp([]byte("no frontmatter\n"), nil); err == nil {
		t.Fatal("addStamp without frontmatter succeeded")
	}
}

func TestUnifiedHunks(t *testing.T) {
	var a, b []string
	for i := 1; i <= 20; i++ {
		a = append(a, "l"+string(rune('a'+i)))
	}
	b = append(b, a...)
	b[1] = "changed-2"
	b[17] = "changed-18"
	d := unified("a", "b", strings.Join(a, "\n")+"\n", strings.Join(b, "\n")+"\n")
	if n := strings.Count(d, "@@ -"); n != 2 {
		t.Fatalf("want 2 hunks, got %d:\n%s", n, d)
	}
	if !strings.Contains(d, "@@ -1,5 +1,5 @@\n") || !strings.Contains(d, "@@ -15,6 +15,6 @@\n") {
		t.Fatalf("hunk headers:\n%s", d)
	}
	if d := unified("a", "b", "x\ny\n", "x\ny"); !strings.Contains(d, "newline at end of file differs") {
		t.Fatalf("trailing-newline-only diff:\n%s", d)
	}
	if unified("a", "b", "same\n", "same\n") != "" {
		t.Fatal("equal inputs produced a diff")
	}
}

// Every shipped skill must parse, match its directory and stamp cleanly.
func TestEmbeddedSkills(t *testing.T) {
	list, err := List(embedded.FS)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, s := range list {
		names[s.Name] = true
	}
	for _, want := range []string{"quick-ticket", "qt-commander", "qt-review", "qt-review-loop", "qt-qa", "qt-pair"} {
		if !names[want] {
			t.Errorf("skill %s is not shipped (have %v)", want, names)
		}
	}
	for _, s := range list {
		md, err := embedded.FS.ReadFile(s.Name + "/SKILL.md")
		if err != nil {
			t.Fatalf("%s: SKILL.md: %v (name must match the directory)", s.Name, err)
		}
		if s.Description == "" {
			t.Errorf("%s: missing description", s.Name)
		}
		if !roundTrips(md) {
			t.Errorf("%s: SKILL.md does not survive stamp/unstamp", s.Name)
		}
		for _, f := range s.Files {
			if strings.ContainsAny(f, " \t") {
				t.Errorf("%s: file %q has whitespace (qt_skill_files is space-separated)", s.Name, f)
			}
			// Skills run on anyone's machine: no paths into one user's home.
			// Reference sibling files relative to the skill's directory.
			b, err := embedded.FS.ReadFile(s.Name + "/" + f)
			if err != nil {
				t.Fatal(err)
			}
			for _, bad := range []string{"~/", "/home/", "/Users/", "$HOME"} {
				if strings.Contains(string(b), bad) {
					t.Errorf("%s/%s: contains %q; skills must not hard-code home or user paths", s.Name, f, bad)
				}
			}
		}
		dir := t.TempDir()
		if a, err := Install(embedded.FS, dir, s.Name, "test", false); err != nil || a != Installed {
			t.Fatalf("%s: install = %s, %v", s.Name, a, err)
		}
	}
}

// skillLineBudget caps a shipped SKILL.md. Anthropic's skill-authoring
// guidance keeps the body under ~500 lines; past that, conditional material
// belongs in reference files the agent loads on demand.
const skillLineBudget = 500

// Every shipped SKILL.md stays within the line budget, so a growing skill
// fails CI instead of being noticed later. Reference files and scripts are
// not counted.
func TestSkillLineBudget(t *testing.T) {
	list, err := List(embedded.FS)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range list {
		t.Run(s.Name, func(t *testing.T) {
			md, err := embedded.FS.ReadFile(s.Name + "/SKILL.md")
			if err != nil {
				t.Fatal(err)
			}
			if n := len(strings.Split(strings.TrimSuffix(string(md), "\n"), "\n")); n > skillLineBudget {
				t.Errorf("%s/SKILL.md is %d lines, over the %d-line budget: move conditional sections into reference files beside it "+
					"(for qt-commander: Auto mode, Outside comments, Pairing)", s.Name, n, skillLineBudget)
			}
		})
	}
}

// roundTrips reports whether an embedded SKILL.md survives addStamp then
// unstamp unchanged (it wouldn't with an empty `metadata:` map or stray
// stamp keys). Tests hold every shipped skill to it.
func roundTrips(md []byte) bool {
	st, err := addStamp(md, map[string]string{keyVersion: "v", keyHash: "h"})
	if err != nil {
		return false
	}
	back, _ := unstamp(st)
	return bytes.Equal(back, md)
}

// Render is exactly what Install writes, so every install path (CLI, MCP,
// HTTP) produces byte-identical files.
func TestRenderMatchesInstall(t *testing.T) {
	src := demoFS(demoMD, "h\n")
	dir := t.TempDir()
	install(t, src, dir, false)
	files, err := Render(src, "demo", "v1")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("render gave %d files, want 2", len(files))
	}
	for f, b := range files {
		if got := read(t, filepath.Join(dir, "demo", filepath.FromSlash(f))); got != string(b) {
			t.Fatalf("%s: rendered\n%s\ninstalled\n%s", f, b, got)
		}
	}
	h, err := Hash(src, "demo")
	if err != nil || !strings.Contains(string(files["SKILL.md"]), h) {
		t.Fatalf("rendered SKILL.md doesn't carry Hash %q (%v)", h, err)
	}
}

// Check on in-memory files agrees with Status on the same files on disk.
func TestCheckMatchesStatus(t *testing.T) {
	src := demoFS(demoMD, "h\n")
	newer := demoFS(strings.Replace(demoMD, "Line two.", "Line two, revised.", 1), "h\n")
	cases := []struct {
		name string
		prep func(dir string)
		src  fstest.MapFS
	}{
		{"current", func(string) {}, src},
		{"outdated", func(string) {}, newer},
		{"edited", func(dir string) {
			p := filepath.Join(dir, "demo", "SKILL.md")
			os.WriteFile(p, []byte(strings.Replace(read(t, p), "Line one.", "Team line.", 1)), 0o644)
		}, src},
		{"edited+outdated", func(dir string) {
			os.WriteFile(filepath.Join(dir, "demo", "ref", "helper.md"), []byte("ours\n"), 0o644)
		}, newer},
		{"crlf", func(dir string) {
			p := filepath.Join(dir, "demo", "SKILL.md")
			os.WriteFile(p, []byte(strings.ReplaceAll(read(t, p), "\n", "\r\n")), 0o644)
		}, src},
		{"helper deleted", func(dir string) { os.Remove(filepath.Join(dir, "demo", "ref", "helper.md")) }, src},
		{"stamp escapes", func(dir string) {
			p := filepath.Join(dir, "demo", "SKILL.md")
			os.WriteFile(p, []byte(strings.Replace(read(t, p), "ref/helper.md", "../../etc/passwd", 1)), 0o644)
		}, src},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			install(t, src, dir, false)
			c.prep(dir)
			want, err := Status(c.src, dir, "demo", "v1")
			if err != nil {
				t.Fatal(err)
			}
			local := map[string][]byte{}
			for _, f := range []string{"SKILL.md", "ref/helper.md"} {
				if b, err := os.ReadFile(filepath.Join(dir, "demo", filepath.FromSlash(f))); err == nil {
					local[f] = b
				}
			}
			got, err := Check(c.src, "demo", "v1", local)
			if err != nil {
				t.Fatal(err)
			}
			if got.String() != want.String() || got.Modified != want.Modified || got.Outdated != want.Outdated {
				t.Fatalf("Check = %s %+v, Status = %s %+v", got, got, want, want)
			}
		})
	}
	if st, _ := Check(src, "demo", "v1", nil); st.Installed {
		t.Fatal("no files must read as not installed")
	}
}
