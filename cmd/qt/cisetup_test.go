package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/client"
	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/model"
)

// ciRepo is a repo whose origin is remote, with origin/HEAD → main as a
// clone would have it.
func ciRepo(t *testing.T, remote string) string {
	t.Helper()
	repo := newRepo(t, remote)
	git(t, repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	return repo
}

func ciPolicies(t *testing.T, srvURL, tok string) []control.CIPolicy {
	t.Helper()
	var out struct {
		Policies []control.CIPolicy `json:"policies"`
	}
	if err := client.New(srvURL, tok).Do(context.Background(), "GET", "/v1/ci/policies", nil, &out); err != nil {
		t.Fatal(err)
	}
	return out.Policies
}

// snapshotFiles maps every file under dir (outside .git) to its content.
func snapshotFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			b, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(dir, p)
			files[rel] = string(b)
		}
		return nil
	})
	return files
}

// noHosts fails if any CI file in repo names the server's or the git
// remote's host.
func noHosts(t *testing.T, repo string, hosts ...string) {
	t.Helper()
	for name, body := range snapshotFiles(t, repo) {
		for _, h := range hosts {
			if strings.Contains(body, h) {
				t.Fatalf("%s names %s:\n%s", name, h, body)
			}
		}
	}
}

func TestCISetupGitLabSelfHosted(t *testing.T) {
	const issuer = "https://git.example.com"
	srvURL, tok := hostedEnv(t, func(s *api.Server) { s.CIIssuers = []string{issuer} })
	srvHost := strings.TrimPrefix(srvURL, "http://")
	for i, remote := range []string{"https://git.example.com/team/sub/app.git", "git@git.example.com:team/sub/app.git"} {
		repo := ciRepo(t, remote)
		qtIn(t, repo, nil, tok, "auth", "login", "--url", srvURL, "--token-stdin").ok(t, "login")

		// --dry-run touches nothing: no files, no policy.
		r := qtIn(t, repo, nil, "", "ci", "setup", "gitlab", "--dry-run").ok(t, "dry run")
		if len(snapshotFiles(t, repo)) != 0 || len(ciPolicies(t, srvURL, tok)) != i {
			t.Fatalf("dry run changed something:\n%s", r.out)
		}
		if i == 0 && (!strings.Contains(r.out, "Policy: would register: jobs from https://git.example.com matching project_path:team/sub/app:ref_type:branch:ref:main (ref_protected=true) act as gitlab-ci (write)") ||
			!strings.Contains(r.out, ".gitlab-ci.yml: would create:") || !strings.Contains(r.out, "(dry run: nothing changed)")) {
			t.Fatalf("dry run:\n%s", r.out)
		}

		r = qtIn(t, repo, nil, "", "ci", "setup", "gitlab").ok(t, "setup")
		want := []string{
			"GitLab project team/sub/app on git.example.com, branch main",
			".gitlab/ci/qt.yml: created",
			".gitlab-ci.yml: created",
			"glab variable set CUTIE_SERVER_URL " + srvURL + " --repo https://git.example.com/team/sub/app",
			"git add .gitlab/ci/qt.yml .gitlab-ci.yml && git commit",
		}
		if i == 0 {
			want = append(want, "Policy: registered cp_")
		} else {
			// The second repo has the same remote: the policy is already there.
			want = append(want, "Policy: already there (cp_")
		}
		for _, w := range want {
			if !strings.Contains(r.out, w) {
				t.Fatalf("setup lacks %q:\n%s", w, r.out)
			}
		}
		ps := ciPolicies(t, srvURL, tok)
		if len(ps) != 1 || ps[0].Issuer != issuer || ps[0].Audience != srvURL || ps[0].Subject != "project_path:team/sub/app:ref_type:branch:ref:main" ||
			ps[0].Claims["ref_protected"] != "true" || ps[0].Principal != "gitlab-ci" || ps[0].Scope != "write" {
			t.Fatalf("policies: %+v", ps)
		}
		noHosts(t, repo, srvHost, "git.example.com")

		// A second run changes nothing and says so.
		before := snapshotFiles(t, repo)
		r = qtIn(t, repo, nil, "", "ci", "setup", "gitlab").ok(t, "setup again")
		for _, w := range []string{"Policy: already there", ".gitlab/ci/qt.yml: already there", ".gitlab-ci.yml: already there (already includes qt)"} {
			if !strings.Contains(r.out, w) {
				t.Fatalf("second run lacks %q:\n%s", w, r.out)
			}
		}
		if strings.Contains(r.out, "git add") || len(ciPolicies(t, srvURL, tok)) != 1 {
			t.Fatalf("second run:\n%s", r.out)
		}
		if after := snapshotFiles(t, repo); len(after) != len(before) || after[".gitlab-ci.yml"] != before[".gitlab-ci.yml"] {
			t.Fatal("second run changed files")
		}
	}
}

func TestCISetupGitLabCom(t *testing.T) {
	srvURL, tok := hostedEnv(t)
	repo := ciRepo(t, "git@gitlab.com:grp/app.git")
	git(t, repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
	os.WriteFile(filepath.Join(repo, ".gitlab-ci.yml"), []byte("test:\n  script: make test\n"), 0o644)
	qtIn(t, repo, nil, tok, "auth", "login", "--url", srvURL, "--token-stdin").ok(t, "login")
	r := qtIn(t, repo, nil, "", "ci", "setup", "gitlab").ok(t, "setup")
	if !strings.Contains(r.out, ".gitlab-ci.yml: updated") || !strings.Contains(r.out, "--repo grp/app") {
		t.Fatalf("setup:\n%s", r.out)
	}
	ps := ciPolicies(t, srvURL, tok)
	if len(ps) != 1 || ps[0].Issuer != "https://gitlab.com" || ps[0].Subject != "project_path:grp/app:ref_type:branch:ref:trunk" {
		t.Fatalf("policies: %+v", ps)
	}
	ci, _ := os.ReadFile(filepath.Join(repo, ".gitlab-ci.yml"))
	if !strings.HasPrefix(string(ci), "test:\n  script: make test\n\n# Post-merge") {
		t.Fatalf(".gitlab-ci.yml:\n%s", ci)
	}

	// A conflicting policy (another principal) is refused, naming it.
	repo2 := ciRepo(t, "https://gitlab.com/grp/app")
	git(t, repo2, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
	r = qtIn(t, repo2, nil, "", "ci", "setup", "gitlab", "--principal", "other-bot")
	if r.code == 0 || !strings.Contains(r.err, "policy "+ps[0].ID+" already trusts") || !strings.Contains(r.err, "qt ci policy rm "+ps[0].ID) {
		t.Fatalf("conflict: %+v", r)
	}
	if len(snapshotFiles(t, repo2)) != 0 {
		t.Fatal("a refused setup wrote files")
	}
}

func TestCISetupGitHub(t *testing.T) {
	srvURL, tok := hostedEnv(t)
	repo := ciRepo(t, "ssh://git@github.com/Owner/repo.git")
	qtIn(t, repo, nil, tok, "auth", "login", "--url", srvURL, "--token-stdin").ok(t, "login")
	r := qtIn(t, repo, nil, "", "ci", "setup", "github").ok(t, "setup")
	for _, w := range []string{".github/actions/setup-qt/action.yml: created", ".github/workflows/qt-done.yml: created",
		"gh variable set CUTIE_SERVER_URL --body " + srvURL + " --repo Owner/repo"} {
		if !strings.Contains(r.out, w) {
			t.Fatalf("setup lacks %q:\n%s", w, r.out)
		}
	}
	ps := ciPolicies(t, srvURL, tok)
	if len(ps) != 1 || ps[0].Issuer != "https://token.actions.githubusercontent.com" || ps[0].Subject != "repo:Owner/repo:ref:refs/heads/main" || ps[0].Principal != "github-ci" {
		t.Fatalf("policies: %+v", ps)
	}
	noHosts(t, repo, strings.TrimPrefix(srvURL, "http://"))

	// A workflow edited since is refused with the diff, and nothing changes.
	wf := filepath.Join(repo, ".github/workflows/qt-done.yml")
	os.WriteFile(wf, []byte("name: mine\n"), 0o644)
	r = qtIn(t, repo, nil, "", "ci", "setup", "github")
	if r.code == 0 || !strings.Contains(r.out, ".github/workflows/qt-done.yml: refused") || !strings.Contains(r.out, "-name: mine") || !strings.Contains(r.err, "nothing changed") {
		t.Fatalf("differing workflow: %+v", r)
	}
	if b, _ := os.ReadFile(wf); string(b) != "name: mine\n" {
		t.Fatal("refused workflow was rewritten")
	}
	qtIn(t, repo, nil, "", "ci", "setup", "github", "--force").ok(t, "--force")
	if b, _ := os.ReadFile(wf); !strings.Contains(string(b), "qt done --merged") {
		t.Fatal("--force didn't replace the workflow")
	}
}

// A self-hosted issuer the server doesn't allow: nothing written, and the
// operator step printed.
func TestCISetupIssuerNotAllowed(t *testing.T) {
	srvURL, tok := hostedEnv(t)
	repo := ciRepo(t, "git@git.example.com:team/app.git")
	qtIn(t, repo, nil, tok, "auth", "login", "--url", srvURL, "--token-stdin").ok(t, "login")
	r := qtIn(t, repo, nil, "", "ci", "setup", "gitlab")
	if r.code == 0 || !strings.Contains(r.out, "Nothing written") ||
		!strings.Contains(r.out, "`qt serve --ci-issuer https://git.example.com` or env `CUTIE_CI_ISSUERS=https://git.example.com`") {
		t.Fatalf("issuer not allowed: %+v", r)
	}
	if len(snapshotFiles(t, repo)) != 0 || len(ciPolicies(t, srvURL, tok)) != 0 {
		t.Fatal("something was written")
	}
}

// Not an admin: the policy command is printed and the repo side still runs.
func TestCISetupNotAdmin(t *testing.T) {
	var write string // root's write token, as qt admin token add makes
	srvURL, tok := hostedEnv(t, func(s *api.Server) {
		w, _ := s.Svc.Ctl.Workspace("acme")
		write, _, _ = s.Svc.Ctl.CreateToken(w.ID, "root", model.ScopeWrite)
	})
	repo := ciRepo(t, "https://gitlab.com/grp/app.git")
	r := qtIn(t, repo, []string{"CUTIE_URL=" + srvURL, "CUTIE_TOKEN=" + write}, "", "ci", "setup", "gitlab").ok(t, "setup")
	want := "qt ci policy add --issuer https://gitlab.com --audience " + srvURL + " --subject project_path:grp/app:ref_type:branch:ref:main --claim ref_protected=true --scope write --principal gitlab-ci"
	if !strings.Contains(r.out, "Policy: skipped (registering one needs admin scope)") || !strings.Contains(r.out, want) || !strings.Contains(r.out, ".gitlab-ci.yml: created") {
		t.Fatalf("non-admin:\n%s", r.out)
	}
	if len(ciPolicies(t, srvURL, tok)) != 0 {
		t.Fatal("a policy was registered")
	}
}

// A local board can't serve CI.
func TestCISetupLocalBoard(t *testing.T) {
	ciTestEnv(t)
	repo := ciRepo(t, "https://gitlab.com/grp/app.git")
	qtIn(t, repo, nil, "", "init", "--yes").ok(t, "init")
	db := boardDB(repo)
	t.Cleanup(func() { stopDaemon(db) })
	if r := qtIn(t, repo, nil, "", "ci", "setup", "gitlab"); r.code == 0 || !strings.Contains(r.err, "local (qt init), which CI can't reach") {
		t.Fatalf("local board: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(repo, ".gitlab-ci.yml")); err == nil {
		t.Fatal("wrote .gitlab-ci.yml")
	}
}
