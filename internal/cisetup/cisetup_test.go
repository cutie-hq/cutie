package cisetup

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	setupqt "github.com/cutie-hq/cutie/actions/setup-qt"
	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/templates"
)

const aud = "https://cutie.example.com"

func plan(t *testing.T, name string, r Repo, root string, o Options) *Setup {
	t.Helper()
	if r.Audience == "" {
		r.Audience = aud
	}
	s, err := Plan(name, r, root, o)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// mustYAML fails unless b parses as YAML, and returns it as a map.
func mustYAML(t *testing.T, what string, b []byte) map[string]any {
	t.Helper()
	var v map[string]any
	if err := yaml.Unmarshal(b, &v); err != nil {
		t.Fatalf("%s doesn't parse as YAML: %v\n%s", what, err, b)
	}
	return v
}

func writeAll(t *testing.T, s *Setup) {
	t.Helper()
	for _, f := range s.Files {
		if err := f.Write(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPolicies(t *testing.T) {
	for _, c := range []struct {
		name            string
		r               Repo
		issuer, subject string
		principal       string
		claims          map[string]string
		variable        string
	}{
		{"gitlab", Repo{Host: "gitlab.com", Path: "grp/app", Branch: "main"},
			"https://gitlab.com", "project_path:grp/app:ref_type:branch:ref:main", "gitlab-ci", map[string]string{"ref_protected": "true"},
			"glab variable set CUTIE_SERVER_URL https://cutie.example.com --repo grp/app"},
		{"gitlab", Repo{Host: "git.example.com", Path: "team/sub/app", Branch: "trunk"},
			"https://git.example.com", "project_path:team/sub/app:ref_type:branch:ref:trunk", "gitlab-ci", map[string]string{"ref_protected": "true"},
			"glab variable set CUTIE_SERVER_URL https://cutie.example.com --repo https://git.example.com/team/sub/app"},
		{"github", Repo{Host: "github.com", Path: "owner/repo", Branch: "main"},
			"https://token.actions.githubusercontent.com", "repo:owner/repo:ref:refs/heads/main", "github-ci", nil,
			"gh variable set CUTIE_SERVER_URL --body https://cutie.example.com --repo owner/repo"},
	} {
		s := plan(t, c.name, c.r, t.TempDir(), Options{})
		p := s.Policy
		if p.Issuer != c.issuer || p.Subject != c.subject || p.Principal != c.principal || p.Scope != "write" || p.Audience != aud {
			t.Errorf("%s %s: policy %+v", c.name, c.r.Host, p)
		}
		if !maps.Equal(p.Claims, c.claims) {
			t.Errorf("%s: claims %v", c.name, p.Claims)
		}
		if v := s.VariableLines()[0]; v != c.variable {
			t.Errorf("%s: variable %q", c.name, v)
		}
	}
	// Wrong provider for the host, bad flags.
	if _, err := Plan("github", Repo{Host: "gitlab.com", Path: "a/b", Branch: "main"}, t.TempDir(), Options{}); err == nil {
		t.Error("github on a gitlab.com remote")
	}
	if _, err := Plan("gitlab", Repo{Host: "github.com", Path: "a/b", Branch: "main"}, t.TempDir(), Options{}); err == nil {
		t.Error("gitlab on a github.com remote")
	}
	if _, err := Plan("gitlab", Repo{Host: "gitlab.com", Path: "a/b", Branch: "main"}, t.TempDir(), Options{Scope: "admin"}); err == nil {
		t.Error("--scope admin")
	}
	if _, err := Plan("bitbucket", Repo{}, t.TempDir(), Options{}); err == nil {
		t.Error("unknown provider")
	}
	// A * would make the subject a glob; whitespace can't be in one.
	for _, r := range []Repo{
		{Host: "github.com", Path: "owner/repo", Branch: "*"},
		{Host: "github.com", Path: "owner/repo", Branch: "release/*"},
		{Host: "gitlab.com", Path: "grp/*", Branch: "main"},
		{Host: "gitlab.com", Path: "grp/app", Branch: "main\n  evil: true"},
	} {
		name := "gitlab"
		if r.Host == "github.com" {
			name = "github"
		}
		if _, err := Plan(name, r, t.TempDir(), Options{}); err == nil || !strings.Contains(err.Error(), "can't hold *") {
			t.Errorf("%q %q: %v", r.Path, r.Branch, err)
		}
	}
}

// Every template renders with a value for each of its placeholders, and
// render refuses a missing value, an unknown one, a malformed tag and an
// unknown filter.
func TestRender(t *testing.T) {
	if len(tmpls) == 0 {
		t.Fatal("no templates")
	}
	for name, body := range tmpls {
		v := vals{}
		for _, m := range placeholderTag.FindAllStringSubmatch(body, -1) {
			v[m[1]] = "x"
		}
		if _, err := render(name, v); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Values aren't scanned for placeholders; filters apply.
	tmpls["t-ok"] = "a {%x%} {%y|sh%} {%x%}"
	tmpls["t-bad-tag"] = "a {% x %}"
	tmpls["t-bad-filter"] = "a {%x|nope%}"
	t.Cleanup(func() { delete(tmpls, "t-ok"); delete(tmpls, "t-bad-tag"); delete(tmpls, "t-bad-filter") })
	if got, err := render("t-ok", vals{"x": "{%y%}", "y": "it's"}); err != nil || got != `a {%y%} 'it'\''s' {%y%}` {
		t.Errorf("render: %q %v", got, err)
	}
	for _, c := range []struct {
		name string
		v    vals
		want string
	}{
		{"t-ok", vals{"x": "1"}, "no value for {%y|sh%}"},
		{"t-ok", vals{"x": "1", "y": "2", "z": "3"}, "has no placeholder z"},
		{"t-bad-tag", vals{"x": "1"}, "malformed"},
		{"t-bad-filter", vals{"x": "1"}, "unknown filter"},
		{"t-none", nil, "no template"},
	} {
		if _, err := render(c.name, c.v); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %v: %v, want %q", c.name, c.v, err, c.want)
		}
	}
}

// Values that land in a printed command are shell-quoted.
func TestCommandsQuoted(t *testing.T) {
	s := plan(t, "gitlab", Repo{Host: "gitlab.com", Path: "grp/app", Branch: "it's"}, t.TempDir(), Options{Principal: "ci"})
	want := `qt ci policy add --issuer https://gitlab.com --audience https://cutie.example.com --subject 'project_path:grp/app:ref_type:branch:ref:it'\''s' --claim ref_protected=true --scope write --principal ci`
	if got := s.PolicyCommand(); got != want {
		t.Fatalf("policy command:\n got %s\nwant %s", got, want)
	}
	if got := s.OperatorStep(); !strings.Contains(got, "qt serve --ci-issuer https://gitlab.com") || !strings.Contains(got, "CUTIE_CI_ISSUERS=https://gitlab.com") {
		t.Fatalf("operator step: %s", got)
	}
	if got := s.CommitCommand(); got != "git add .gitlab/ci/qt.yml .gitlab-ci.yml && git commit -m 'ci: complete tickets on merge (qt ci setup)'" {
		t.Fatalf("commit: %s", got)
	}
}

func TestMatch(t *testing.T) {
	s := plan(t, "gitlab", Repo{Host: "gitlab.com", Path: "grp/app", Branch: "main"}, t.TempDir(), Options{})
	mine := control.CIPolicy{ID: "cp_1", Issuer: "https://gitlab.com", Audience: aud, Subject: s.Policy.Subject,
		Claims: map[string]string{"ref_protected": "true"}, Scope: "write", Principal: "gitlab-ci"}
	other := mine
	other.ID, other.Subject = "cp_2", "project_path:grp/other:ref_type:branch:ref:main"
	if same, conflict := s.Match([]control.CIPolicy{other, mine}); same == nil || same.ID != "cp_1" || conflict != nil {
		t.Fatalf("same: %v %v", same, conflict)
	}
	diff := mine
	diff.ID, diff.Principal = "cp_3", "bot"
	if same, conflict := s.Match([]control.CIPolicy{other, diff}); same != nil || conflict == nil || conflict.ID != "cp_3" {
		t.Fatalf("conflict: %v %v", same, conflict)
	}
	noClaim := mine
	noClaim.Claims = nil
	if _, conflict := s.Match([]control.CIPolicy{noClaim}); conflict == nil {
		t.Fatal("a policy without ref_protected is a conflict")
	}
	if same, conflict := s.Match([]control.CIPolicy{other}); same != nil || conflict != nil {
		t.Fatal("unrelated")
	}
}

func TestGitLabFiles(t *testing.T) {
	r := Repo{Host: "gitlab.com", Path: "grp/app", Branch: "main"}
	component := func(root string) []byte {
		b, err := os.ReadFile(filepath.Join(root, ".gitlab/ci/qt.yml"))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	// No .gitlab-ci.yml: a minimal one; the component is the template, byte for byte.
	root := t.TempDir()
	s := plan(t, "gitlab", r, root, Options{})
	if s.Files[0].State != Create || s.Files[1].State != Create {
		t.Fatalf("states %v %v", s.Files[0].State, s.Files[1].State)
	}
	writeAll(t, s)
	if !bytes.Equal(component(root), templates.QtYML) {
		t.Fatal("vendored component differs from templates/qt.yml")
	}
	ci, _ := os.ReadFile(filepath.Join(root, ".gitlab-ci.yml"))
	// The file's only job: GitLab never runs a pipeline of .post jobs alone.
	if stage := includeOf(t, checkInclude(t, ci, 1))["inputs"].(map[string]any)["stage"]; stage != "test" {
		t.Fatalf("minimal file's stage: %v\n%s", stage, ci)
	}
	// Again: nothing to do.
	s = plan(t, "gitlab", r, root, Options{})
	if s.Files[0].State != Same || s.Files[1].State != Same || s.CommitCommand() != "" {
		t.Fatalf("second run: %v %v", s.Files[0].State, s.Files[1].State)
	}

	// An existing file without include: appended, the rest untouched.
	root = t.TempDir()
	orig := "stages: [test]\n\ntest:\n  script: make test   # keep: odd  spacing"
	os.WriteFile(filepath.Join(root, ".gitlab-ci.yml"), []byte(orig), 0o600)
	s = plan(t, "gitlab", r, root, Options{})
	writeAll(t, s)
	ci, _ = os.ReadFile(filepath.Join(root, ".gitlab-ci.yml"))
	if !strings.HasPrefix(string(ci), orig+"\n\n# Post-merge") {
		t.Fatalf("append:\n%s", ci)
	}
	// Windows has no file modes: only the read-only bit maps to one.
	if st, _ := os.Stat(filepath.Join(root, ".gitlab-ci.yml")); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	v := checkInclude(t, ci, 1)
	if v["test"] == nil {
		t.Fatal("the test job is gone")
	}
	if _, ok := includeOf(t, v)["inputs"].(map[string]any)["stage"]; ok {
		t.Fatal("an appended include sets a stage")
	}
	if s := plan(t, "gitlab", r, root, Options{}); s.Files[1].State != Same {
		t.Fatal("append isn't idempotent")
	}

	// A block-list include: the entry goes under it, at its indent.
	for _, indent := range []string{"", "  "} {
		root = t.TempDir()
		orig = "include:   # shared\n\n" + indent + "- project: ops/ci\n" + indent + "  file: base.yml\n\ntest:\n  script: make test\n"
		os.WriteFile(filepath.Join(root, ".gitlab-ci.yml"), []byte(orig), 0o644)
		s = plan(t, "gitlab", r, root, Options{})
		writeAll(t, s)
		ci, _ = os.ReadFile(filepath.Join(root, ".gitlab-ci.yml"))
		checkInclude(t, ci, 2)
		if !strings.HasSuffix(string(ci), indent+"- project: ops/ci\n"+indent+"  file: base.yml\n\ntest:\n  script: make test\n") {
			t.Fatalf("insert (indent %q):\n%s", indent, ci)
		}
	}

	// CRLF line endings: still the existing block-list include.
	root = t.TempDir()
	os.WriteFile(filepath.Join(root, ".gitlab-ci.yml"), []byte("include:\r\n  - project: ops/ci\r\n    file: base.yml\r\n"), 0o644)
	writeAll(t, plan(t, "gitlab", r, root, Options{}))
	ci, _ = os.ReadFile(filepath.Join(root, ".gitlab-ci.yml"))
	checkInclude(t, ci, 2)
	if n := strings.Count(string(ci), "include:"); n != 1 {
		t.Fatalf("%d include: keys:\n%s", n, ci)
	}

	// A commented-out include isn't one: the include is added.
	root = t.TempDir()
	os.WriteFile(filepath.Join(root, ".gitlab-ci.yml"), []byte("# include:\n#   - local: .gitlab/ci/qt.yml\ntest:\n  script: make\n"), 0o644)
	if s := plan(t, "gitlab", r, root, Options{}); s.Files[1].State != Update {
		t.Fatalf("commented-out include: %v", s.Files[1].State)
	}

	// Already includes qt: left alone. From the vendored copy, the copy is
	// still checked; from elsewhere, no copy is written.
	root = t.TempDir()
	os.WriteFile(filepath.Join(root, ".gitlab-ci.yml"), []byte("include:\n  - local: .gitlab/ci/qt.yml  # qt\n"), 0o644)
	if s := plan(t, "gitlab", r, root, Options{}); len(s.Files) != 2 || s.Files[0].State != Create || s.Files[1].State != Same {
		t.Fatalf("include of the copy: %+v", s.Files)
	}
	for _, existing := range []string{
		"include:\n  - local: templates/qt.yml\n",
		"include:\n  - component: $CI_SERVER_FQDN/grp/cutie/qt@1.0\n",
	} {
		root = t.TempDir()
		os.WriteFile(filepath.Join(root, ".gitlab-ci.yml"), []byte(existing), 0o644)
		s := plan(t, "gitlab", r, root, Options{})
		if len(s.Files) != 1 || s.Files[0].Path != ".gitlab-ci.yml" || s.Files[0].State != Same || s.CommitCommand() != "" {
			t.Fatalf("existing include %q: %+v", existing, s.Files)
		}
	}

	// A scalar, flow or map include: refused with the snippet.
	for _, existing := range []string{"include: base.yml\n", "include: [base.yml]\n", "include:\n  local: base.yml\n"} {
		root = t.TempDir()
		os.WriteFile(filepath.Join(root, ".gitlab-ci.yml"), []byte(existing), 0o644)
		s := plan(t, "gitlab", r, root, Options{})
		if f := s.Files[1]; f.State != Refused || !strings.Contains(f.Note, "- local: \".gitlab/ci/qt.yml\"") || f.Write() == nil {
			t.Fatalf("include %q: %v %s", existing, f.State, f.Note)
		}
		if len(s.Refused()) != 1 {
			t.Fatal("Refused()")
		}
	}

	// A vendored component that differs: refused with a diff, replaced with --force.
	root = t.TempDir()
	os.MkdirAll(filepath.Join(root, ".gitlab/ci"), 0o755)
	os.WriteFile(filepath.Join(root, ".gitlab/ci/qt.yml"), []byte("old: true\n"), 0o644)
	s = plan(t, "gitlab", r, root, Options{})
	if f := s.Files[0]; f.State != Refused || !strings.Contains(f.Diff, "-old: true") {
		t.Fatalf("differing component: %v %s", f.State, f.Diff)
	}
	s = plan(t, "gitlab", r, root, Options{Force: true})
	writeAll(t, s)
	if !bytes.Equal(component(root), templates.QtYML) {
		t.Fatal("--force didn't replace it")
	}
}

// checkInclude parses .gitlab-ci.yml and checks it has n includes, the
// last-added one ours.
func checkInclude(t *testing.T, ci []byte, n int) map[string]any {
	t.Helper()
	v := mustYAML(t, ".gitlab-ci.yml", ci)
	inc, _ := v["include"].([]any)
	if len(inc) != n {
		t.Fatalf("includes: %v\n%s", v["include"], ci)
	}
	for _, i := range inc {
		m, _ := i.(map[string]any)
		if m["local"] == ".gitlab/ci/qt.yml" {
			if m["inputs"].(map[string]any)["url"] != "$CUTIE_SERVER_URL" || m["rules"].([]any)[0].(map[string]any)["if"] != "$CUTIE_SERVER_URL" {
				t.Fatalf("include: %v", m)
			}
			return v
		}
	}
	t.Fatalf("no qt include:\n%s", ci)
	return nil
}

// includeOf is the qt entry of a parsed .gitlab-ci.yml's include list.
func includeOf(t *testing.T, v map[string]any) map[string]any {
	t.Helper()
	for _, i := range v["include"].([]any) {
		if m, _ := i.(map[string]any); m["local"] == ".gitlab/ci/qt.yml" {
			return m
		}
	}
	t.Fatal("no qt include")
	return nil
}

func TestGitHubFiles(t *testing.T) {
	r := Repo{Host: "github.com", Path: "owner/repo", Branch: "trunk"}
	root := t.TempDir()
	s := plan(t, "github", r, root, Options{})
	writeAll(t, s)
	action, _ := os.ReadFile(filepath.Join(root, ".github/actions/setup-qt/action.yml"))
	if !bytes.Equal(action, setupqt.ActionYML) {
		t.Fatal("vendored action differs from actions/setup-qt/action.yml")
	}
	mustYAML(t, "action.yml", action)
	wf, _ := os.ReadFile(filepath.Join(root, ".github/workflows/qt-done.yml"))
	v := mustYAML(t, "qt-done.yml", wf)
	on := v["on"].(map[string]any)
	if b := on["push"].(map[string]any)["branches"].([]any); len(b) != 1 || b[0] != "trunk" {
		t.Fatalf("branches: %v", b)
	}
	if _, ok := on["workflow_dispatch"]; !ok {
		t.Fatal("no workflow_dispatch")
	}
	job := v["jobs"].(map[string]any)["qt-done"].(map[string]any)
	if job["if"] != "vars.CUTIE_SERVER_URL != '' && github.ref == 'refs/heads/trunk'" {
		t.Fatalf("if: %v", job["if"])
	}
	for _, want := range []string{"id-token: write", "fetch-depth: 0", "uses: ./.github/actions/setup-qt", "url: ${{ vars.CUTIE_SERVER_URL }}", `run: qt done --merged="$BEFORE..$GITHUB_SHA"`, "BEFORE: ${{ github.event.before }}"} {
		if !strings.Contains(string(wf), want) {
			t.Fatalf("workflow lacks %q:\n%s", want, wf)
		}
	}
	if s := plan(t, "github", r, root, Options{}); s.Files[0].State != Same || s.Files[1].State != Same {
		t.Fatal("second run isn't a no-op")
	}
	// A workflow that differs (here: another branch) is refused with a diff.
	s = plan(t, "github", Repo{Host: "github.com", Path: "owner/repo", Branch: "main"}, root, Options{})
	if f := s.Files[1]; f.State != Refused || !strings.Contains(f.Diff, "+    branches: [\"main\"]") {
		t.Fatalf("differing workflow: %v\n%s", f.State, f.Diff)
	}
	// Odd branch names stay valid YAML.
	s = plan(t, "github", Repo{Host: "github.com", Path: "owner/repo", Branch: `rel/"x"'y`}, t.TempDir(), Options{})
	v = mustYAML(t, "odd branch", s.Files[1].New)
	if b := v["on"].(map[string]any)["push"].(map[string]any)["branches"].([]any)[0]; b != `rel/"x"'y` {
		t.Fatalf("odd branch: %v", b)
	}
}

// The vendored GitLab component parses as YAML (two documents: spec, job),
// and its job waits for no other (T-137): a failed test, build or deploy
// job never skips it.
func TestTemplateYAML(t *testing.T) {
	dec := yaml.NewDecoder(bytes.NewReader(templates.QtYML))
	for i := range 2 {
		var v map[string]any
		if err := dec.Decode(&v); err != nil {
			t.Fatalf("templates/qt.yml document %d: %v", i, err)
		}
		if i == 1 {
			job := v["qt"].(map[string]any)
			rules := job["rules"].([]any)
			if len(rules) != 2 || !strings.Contains(rules[1].(map[string]any)["if"].(string), `"web"`) {
				t.Fatalf("rules: %v", rules)
			}
			if needs, ok := job["needs"].([]any); !ok || len(needs) != 0 {
				t.Fatalf("needs: %#v, want []", job["needs"])
			}
			if d := job["variables"].(map[string]any)["GIT_DEPTH"]; d != "0" {
				t.Fatalf("GIT_DEPTH: %#v, want \"0\"", d)
			}
		}
	}
}
