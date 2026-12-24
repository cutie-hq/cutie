package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cutie-hq/cutie/internal/model"
)

// The e2e tests run qt as separate processes: the test binary re-executes
// itself with CUTIE_TEST_MAIN=1 and runs main(), so a daemon it starts
// (os.Executable) is this binary too. CUTIE_TEST_VERSION stands in for the
// build stamp; CUTIE_TEST_SOCK_DIR, when set, is where a long path's
// socket goes instead of the user's runtime dir. XDG_CONFIG_HOME, when
// set, is where the config goes on every OS (os.UserConfigDir reads it
// on Linux only), so the tests' isolation holds on Windows too.
func TestMain(m *testing.M) {
	sockBase = func() string {
		if d := os.Getenv("CUTIE_TEST_SOCK_DIR"); d != "" {
			return d
		}
		return defaultSockBase()
	}
	userConfigDir = func() (string, error) {
		if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
			return d, nil
		}
		return os.UserConfigDir()
	}
	if os.Getenv("CUTIE_TEST_MAIN") == "1" {
		if v := os.Getenv("CUTIE_TEST_VERSION"); v != "" {
			version = v
		}
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// result is one qt run.
type result struct {
	out, err string
	code     int
}

// qtIn runs qt in dir with extra environment (KEY=value) and stdin.
func qtIn(t *testing.T, dir string, env []string, stdin string, args ...string) result {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	cmd.Dir = dir
	// GORACE: a race-built binary otherwise sleeps a second at exit.
	cmd.Env = append(append(os.Environ(), "CUTIE_TEST_MAIN=1", "GORACE=atexit_sleep_ms=0"), env...)
	cmd.Stdin = strings.NewReader(stdin)
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	r := result{out: o.String(), err: e.String()}
	if ee, ok := err.(*exec.ExitError); ok {
		r.code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return r
}

// comments reads the branch's ticket's comments as JSON.
func comments(t *testing.T, dir string) []model.Comment {
	t.Helper()
	var v struct{ Comments []model.Comment }
	if err := json.Unmarshal([]byte(qtIn(t, dir, nil, "", "get", "--json", "-f", "comments").ok(t, "get comments").out), &v); err != nil {
		t.Fatal(err)
	}
	return v.Comments
}

// ok fails the test unless r exited 0.
func (r result) ok(t *testing.T, what string) result {
	t.Helper()
	if r.code != 0 {
		t.Fatalf("%s: exit %d\nstdout: %s\nstderr: %s", what, r.code, r.out, r.err)
	}
	return r
}

// git runs git in dir.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "init.defaultBranch=main"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newRepo is a git repo with one commit and, when remote is set, an origin.
func newRepo(t *testing.T, remote string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	dir, _ = filepath.EvalSymlinks(dir)
	git(t, dir, "init", "-q")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
	if remote != "" {
		git(t, dir, "remote", "add", "origin", remote)
	}
	return dir
}

// Hosted: log in, map the repo to a project, and the CLI defaults to it;
// a worktree of the repo shares the mapping, and a branch named after a
// ticket supplies the id.
func TestHostedRepoProject(t *testing.T) {
	srvURL, tok := hostedEnv(t)
	repo := newRepo(t, "git@Git.Example.com:team/app.git")
	qtIn(t, repo, nil, tok, "auth", "login", "--url", srvURL, "--token-stdin").ok(t, "login")
	if r := qtIn(t, repo, nil, "", "config", "set", "project", "ops").ok(t, "set project"); r.out != "git.example.com/team/app → project OPS\n" {
		t.Fatalf("set project: %q", r.out)
	}
	qtIn(t, repo, nil, "", "new", "first").ok(t, "new")
	if r := qtIn(t, repo, nil, "", "new", "--project", "T", "other").ok(t, "new T"); r.out != "created T-1\n" {
		t.Fatalf("new --project T: %s", r.out)
	}
	if r := qtIn(t, repo, nil, "", "ls").ok(t, "ls"); !strings.Contains(r.out, "OPS-1") || strings.Contains(r.out, "T-1") {
		t.Fatalf("ls: %s", r.out)
	}
	if r := qtIn(t, repo, nil, "", "ls", "--all-projects").ok(t, "ls all"); !strings.Contains(r.out, "OPS-1") || !strings.Contains(r.out, "T-1") {
		t.Fatalf("ls --all-projects: %s", r.out)
	}
	if r := qtIn(t, repo, nil, "", "claim").ok(t, "claim"); !strings.HasPrefix(r.out, "OPS-1 ") {
		t.Fatalf("claim: %s", r.out)
	}
	if r := qtIn(t, repo, nil, "", "config", "show").ok(t, "show"); !strings.Contains(r.out, "project  OPS (repo git.example.com/team/app)") {
		t.Fatalf("config show: %s", r.out)
	}

	// A worktree on a ticket branch: same repo identity, id from the branch.
	wt := filepath.Join(filepath.Dir(repo), "wt")
	git(t, repo, "worktree", "add", "-q", "-b", "t-1-other", wt)
	if r := qtIn(t, wt, nil, "", "get", "-f", "id,title").ok(t, "get"); r.out != "T-1  other\n" || r.err != "(T-1 from branch t-1-other)\n" {
		t.Fatalf("get from branch: %q %q", r.out, r.err)
	}
	if r := qtIn(t, wt, nil, "", "claim").ok(t, "claim branch"); !strings.HasPrefix(r.out, "T-1 ") {
		t.Fatalf("claim from branch: %s", r.out)
	}
	qtIn(t, wt, nil, "", "comment", "from the branch").ok(t, "comment")
	// A lone ticket id is a comment missing its text, not a comment saying "T-1".
	if r := qtIn(t, wt, nil, "", "comment", "T-1"); r.code == 0 || !strings.Contains(r.err, "missing comment text: qt comment T-1 \"<text>\"") {
		t.Fatalf("comment with only an id: %+v", r)
	}
	if r := qtIn(t, wt, nil, "", "get", "-f", "comments").ok(t, "comments"); strings.Count(r.out, "\n#") != 1 || !strings.Contains(r.out, "\n  from the branch\n") {
		t.Fatalf("one comment, the branch's: %s", r.out)
	}
	// A plain qt get (--fields all) shows it too (T-246).
	if r := qtIn(t, wt, nil, "", "get").ok(t, "get"); !strings.Contains(r.out, "\n  from the branch\n") {
		t.Fatalf("get without -f leaves out the comment: %s", r.out)
	}
	// Text that is exactly a subcommand's name needs --.
	qtIn(t, wt, nil, "", "comment", "--", "add").ok(t, "comment -- add")
	if r := qtIn(t, wt, nil, "", "get", "-f", "comments").ok(t, "comments"); !strings.Contains(r.out, "\n  add\n") {
		t.Fatalf("comment -- add: %s", r.out)
	}
	// --outcome marks a stage's result, shown on the comment's header line (T-224).
	qtIn(t, wt, nil, "", "comment", "--outcome", "passed", "stage done").ok(t, "comment --outcome")
	if r := qtIn(t, wt, nil, "", "get", "-f", "comments").ok(t, "comments"); !strings.Contains(r.out, " outcome passed\n  stage done\n") {
		t.Fatalf("comment --outcome: %s", r.out)
	}
	if r := qtIn(t, wt, nil, "", "comment", "--outcome", "done", "x"); r.code == 0 || !strings.Contains(r.err, "outcome is passed or failed") {
		t.Fatalf("comment --outcome done: %+v", r)
	}
	// --body-file posts a file's text exactly, - for stdin; a bare "-" as the
	// text is refused rather than posted, as is text beside --body-file (T-245).
	md := "## Plan\n\n- run `make test` and \"quote\" it\n- $HOME stays $HOME\n"
	f := filepath.Join(t.TempDir(), "plan.md")
	if err := os.WriteFile(f, []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	qtIn(t, wt, nil, "", "comment", "T-1", "--body-file", f).ok(t, "comment --body-file")
	qtIn(t, wt, nil, md, "comment", "--body-file", "-", "--outcome", "passed").ok(t, "comment --body-file -")
	cs := comments(t, wt)
	if len(cs) != 5 || cs[3].Body != md || cs[4].Body != md || cs[4].Outcome != "passed" {
		t.Fatalf("--body-file comments: %+v", cs)
	}
	if r := qtIn(t, wt, nil, md, "comment", "T-1", "-"); r.code == 0 || !strings.Contains(r.err, "use --body-file - to read the comment from stdin") {
		t.Fatalf("comment T-1 -: %+v", r)
	}
	if r := qtIn(t, wt, nil, "", "comment", "T-1", "text", "--body-file", f); r.code == 0 || !strings.Contains(r.err, "comment text and --body-file together") {
		t.Fatalf("text and --body-file: %+v", r)
	}
	if r := qtIn(t, wt, nil, "", "comment", "text", "--body-file", f); r.code == 0 || !strings.Contains(r.err, "comment text and --body-file together") {
		t.Fatalf("branch text and --body-file: %+v", r)
	}
	if cs := comments(t, wt); len(cs) != 5 {
		t.Fatalf("refused comments posted: %+v", cs)
	}
	if r := qtIn(t, wt, nil, "", "claim", "--next").ok(t, "claim --next"); r.out != "nothing to claim\n" {
		t.Fatalf("claim --next (OPS has nothing left): %s", r.out)
	}
	if r := qtIn(t, wt, nil, "", "claim", "T-1", "--label", "x"); r.code == 0 || !strings.Contains(r.err, "--label applies only to qt claim without ids") {
		t.Fatalf("ids with a filter: %+v", r)
	}
	// qt batch fills the default project into a create op that names none,
	// and keeps the one an op names.
	batch := `[{"op":"create","title":"batched"},{"op":"create","project":"T","title":"batched T"}]`
	if r := qtIn(t, repo, nil, batch, "batch").ok(t, "batch"); r.out != "created OPS-2\ncreated T-2\n" {
		t.Fatalf("batch: %q", r.out)
	}
	// CUTIE_URL/CUTIE_TOKEN still win, and a bad login says how to log in.
	if r := qtIn(t, repo, []string{"CUTIE_TOKEN=cutie_bogus"}, "", "ls"); r.code == 0 || !strings.Contains(r.err, "unauthorized") {
		t.Fatalf("CUTIE_TOKEN override: %+v", r)
	}
	qtIn(t, repo, nil, "", "auth", "logout").ok(t, "logout")
	if r := qtIn(t, repo, nil, "", "ls"); r.code == 0 || !strings.Contains(r.err, "qt auth login") {
		t.Fatalf("logged out: %+v", r)
	}
}

func TestNormalizeRemote(t *testing.T) {
	for _, in := range []string{
		"git@Host.example.com:a/b.git",
		"https://host.example.com/a/b",
		"https://user@host.example.com/a/b.git/",
		"ssh://git@host.example.com:2222/a/b",
		"ssh://git@HOST.example.com/a/b.git",
	} {
		if got := normalizeRemote(in); got != "host.example.com/a/b" {
			t.Errorf("normalizeRemote(%q) = %q", in, got)
		}
	}
	if got := normalizeRemote("/srv/git/app.git"); got != "/srv/git/app" {
		t.Errorf("path remote: %q", got)
	}
}

func TestBranchID(t *testing.T) {
	for branch, want := range map[string]string{
		"t-65-pinnable-labels": "T-65",
		"OPS-7":                "OPS-7",
		"auth2-12-x":           "AUTH2-12",
		"main":                 "",
		"fix-login":            "",
		"t-65x":                "",
	} {
		got := ""
		if m := branchID.FindStringSubmatch(branch); m != nil {
			got = strings.ToUpper(m[1]) + "-" + m[2]
		}
		if got != want {
			t.Errorf("%s: got %q, want %q", branch, got, want)
		}
	}
}
