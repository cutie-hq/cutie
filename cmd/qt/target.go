package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/brendanstennett/quick-ticket/internal/client"
	"github.com/brendanstennett/quick-ticket/internal/control"
	"github.com/brendanstennett/quick-ticket/internal/model"
)

// target is the board a command talks to, resolved once per run.
type target struct {
	local      bool
	db         string // local: the board's .qt/db
	as         string // local: the actor (X-QT-As)
	url, token string // hosted
	via        string // how the board was found, for qt config show

	project     string // default project prefix ("" = none)
	projectFrom string // where project came from
	repo        string // repo identity, when looked up
}

// tgt is this run's board (set by resolveTarget).
var tgt *target

var (
	// globalFlag forces the global login even when a local board is found.
	globalFlag bool
	// asFlag names the local actor (--as).
	asFlag string
	// asOnlyLocal, when set, makes --as against a server a warning instead
	// of an error: qt mcp --as is one config line for every repo, some of
	// them on a server.
	asOnlyLocal bool
)

// errNoBoard is a run with nothing resolved.
var errNoBoard = errors.New("no quick-ticket board here: run qt init to create one next to the repo, or qt auth login to use a server")

// resolveTarget finds the board, first match wins:
//  1. --global: the global login (QT_URL / QT_TOKEN override its fields);
//  2. QT_URL / QT_TOKEN (a server) or QT_DB (a local board); in a CI job,
//     QT_URL with no QT_TOKEN exchanges the job's OIDC token (ciIdentity);
//  3. a .qt/db found from the working directory (findLocalDB): a local file
//     wins over the login;
//  4. the repo's project mapping plus the global login;
//  5. the global login with its default project.
//
// A local board reads nothing from the global config: the repos mapping and
// the login's default project describe projects on the login's server.
//
// Nothing found is errNoBoard.
func resolveTarget() (*target, error) {
	envURL, envTok, envDB := os.Getenv("QT_URL"), os.Getenv("QT_TOKEN"), os.Getenv("QT_DB")
	hostedEnv := envURL != "" || envTok != ""
	via := ""
	switch {
	case globalFlag:
		via = "--global"
	case envDB != "" && hostedEnv:
		return nil, errors.New("QT_DB names a local board and QT_URL/QT_TOKEN a server: unset one")
	case envDB != "":
		db, err := canonDB(envDB)
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(db); err != nil {
			return nil, fmt.Errorf("QT_DB=%s: no board there (qt init --path %s creates one)", envDB, filepath.Dir(db))
		}
		return localTarget(db, "QT_DB")
	case hostedEnv:
		via = "QT_URL/QT_TOKEN"
	default:
		db, how, err := findLocalDB()
		if err != nil {
			return nil, err
		}
		if db != "" {
			return localTarget(db, how)
		}
	}
	g, err := loadGlobal()
	if err != nil {
		return nil, err
	}
	if via == "" {
		if g.login() == nil {
			return nil, errNoBoard
		}
		via = "global login"
	}
	return hostedTarget(g, via)
}

// localTarget is a local board and the actor to use on it. It has no
// default project: commands cover the whole board.
func localTarget(db, via string) (*target, error) {
	as := asFlag
	if as == "" {
		as = os.Getenv("QT_AS")
	}
	if as == "" {
		as = fallbackActor()
	}
	if err := control.ValidPrincipal(as); err != nil {
		return nil, fmt.Errorf("actor %q (--as, QT_AS or $USER): use 1-64 of a-z 0-9 - _ ., not me, - or system", as)
	}
	db, err := canonDB(db)
	if err != nil {
		return nil, err
	}
	return &target{local: true, db: db, as: as, via: via}, nil
}

// hostedTarget is the global login, with QT_URL / QT_TOKEN overriding.
func hostedTarget(g *globalConfig, via string) (*target, error) {
	if asFlag != "" {
		if !asOnlyLocal {
			return nil, errors.New("--as works only on a local board: on a server the token is the identity")
		}
		fmt.Fprintf(os.Stderr, "qt: --as %s ignored: this repo uses a server, where the token is the identity\n", asFlag)
	}
	envURL, envTok := os.Getenv("QT_URL"), os.Getenv("QT_TOKEN")
	t := &target{via: via}
	l := g.login()
	if l != nil {
		t.url, t.token = l.URL, l.Token
	}
	if envURL != "" {
		t.url = envURL
	}
	if envTok != "" {
		t.token = envTok
	} else if envURL != "" {
		// A CI job with no stored secret: exchange its OIDC token.
		jwt, from, err := ciIdentity(envURL)
		if err != nil {
			return nil, err
		}
		if jwt != "" {
			if t.token, err = exchangeCIToken(envURL, jwt); err != nil {
				return nil, err
			}
			t.via += " + CI identity (" + from + ")"
		}
	}
	if t.url == "" || t.token == "" {
		return nil, errNotLoggedIn
	}
	t.setProject(g, l)
	return t, nil
}

// setProject picks a hosted target's default project: the repo's mapping,
// else the login's default when the target is that login's server.
func (t *target) setProject(g *globalConfig, l *login) {
	if len(g.Repos) > 0 {
		if r, ok := currentRepo(); ok {
			t.repo = r.identity()
			if p := g.repoProject(t.repo); p != "" {
				t.project, t.projectFrom = p, "repo "+t.repo
				return
			}
		}
	}
	if l != nil && l.Project != "" && l.URL == t.url {
		t.project, t.projectFrom = l.Project, "global login"
	}
}

// client returns a client for the board.
func (t *target) client() *client.Client {
	if t.local {
		return localClient(t.db, t.as)
	}
	return client.New(t.url, t.token)
}

// findLocalDB looks for a .qt/db from the working directory up. Inside a
// git repo the walk stops at the work tree's top and then tries the main
// checkout, so a linked worktree uses the main checkout's board and a
// stray .qt/db above the repo never captures it. Outside git it walks to /.
// db is "" when none is found. A .qt/ that holds board files but no db is
// an error (halfBoard), not a reason to fall back to the login.
func findLocalDB() (db, how string, err error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", "", err
	}
	if real, err := filepath.EvalSymlinks(wd); err == nil {
		wd = real
	}
	r, inGit := repoAt(wd)
	for d := wd; ; {
		if p := boardDB(d); isFile(p) {
			return p, "found from " + wd, nil
		}
		if err := halfBoard(d); err != nil {
			return "", "", err
		}
		parent := filepath.Dir(d)
		if (inGit && d == r.top) || parent == d {
			break
		}
		d = parent
	}
	if inGit {
		if p := boardDB(r.mainCheckout()); isFile(p) {
			return p, "the main checkout's board", nil
		}
		if err := halfBoard(r.mainCheckout()); err != nil {
			return "", "", err
		}
	}
	return "", "", nil
}

// halfBoard is an error when dir's .qt/ has no db but holds a board's
// other files (a deleted or half-made board). A .qt/ that is empty or
// holds only other things (make run's .qt/run) is not a board.
func halfBoard(dir string) error {
	qt := filepath.Join(dir, boardDir)
	for _, f := range boardFiles[1:] {
		f = strings.TrimSuffix(f, "/x") // blobs/
		if _, err := os.Lstat(filepath.Join(qt, f)); err == nil {
			return fmt.Errorf("no board in %s (it has %s but no %s): run qt init, or remove %s", qt, f, dbName, qt)
		}
	}
	return nil
}

// defaultBoardDir is where qt init puts a board: next to the main
// checkout's .git, else the working directory.
func defaultBoardDir() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if r, ok := repoAt(wd); ok {
		return r.mainCheckout(), nil
	}
	return wd, nil
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

// --- git ---------------------------------------------------------------------

// gitRepo locates the repo around a directory.
type gitRepo struct {
	top    string // the work tree's top level
	common string // the git common dir (the main checkout's .git for a linked worktree)
}

// currentRepo is the repo around the working directory.
func currentRepo() (gitRepo, bool) {
	wd, err := os.Getwd()
	if err != nil {
		return gitRepo{}, false
	}
	return repoAt(wd)
}

// repoAt runs git rev-parse in dir; ok is false outside a work tree (or
// without git).
func repoAt(dir string) (gitRepo, bool) {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir").Output()
	if err != nil {
		return gitRepo{}, false
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 2 {
		return gitRepo{}, false
	}
	return gitRepo{top: lines[0], common: lines[1]}, true
}

// mainCheckout is the directory holding the main checkout's .git: a linked
// worktree resolves to the checkout it was added from. Submodules and
// other layouts keep their own top level.
func (r gitRepo) mainCheckout() string {
	if filepath.Base(r.common) == ".git" {
		return filepath.Dir(r.common)
	}
	return r.top
}

// identity names the repo the same way in every clone and worktree: its
// normalized origin (or only) remote, else its git common dir.
func (r gitRepo) identity() string {
	if _, u := r.primaryRemote(); u != "" {
		return normalizeRemote(u)
	}
	return r.common
}

// primaryRemote is the remote that identifies the repo: origin, else the
// only one. Both are "" when there is neither.
func (r gitRepo) primaryRemote() (name, url string) {
	out, _ := exec.Command("git", "-C", r.top, "config", "--get-regexp", `^remote\..*\.url$`).Output()
	remotes := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		k, v, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(k, "remote."), ".url")
		remotes[name] = v
	}
	if u, ok := remotes["origin"]; ok {
		return "origin", u
	}
	if len(remotes) == 1 {
		for n, u := range remotes {
			return n, u
		}
	}
	return "", ""
}

// normalizeRemote maps a remote URL to host/path, so that
// git@host:a/b.git, https://host/a/b and ssh://git@host:22/a/b/ are one
// repo: scheme, user and port dropped, host lowercased, .git and trailing
// slashes stripped.
func normalizeRemote(raw string) string {
	raw = strings.TrimSpace(raw)
	var host, path string
	if u, err := url.Parse(raw); err == nil && u.Scheme != "" && u.Host != "" {
		host, path = u.Hostname(), u.Path
	} else if at, rest, ok := strings.Cut(raw, ":"); ok && !strings.Contains(at, "/") {
		// scp-like: [user@]host:path
		if _, h, ok := strings.Cut(at, "@"); ok {
			at = h
		}
		host, path = at, rest
	} else {
		path = strings.TrimPrefix(raw, "file://") // a local path remote
	}
	path = strings.TrimRight(path, "/")
	path = strings.TrimSuffix(path, ".git")
	path = strings.Trim(path, "/")
	if host == "" {
		return "/" + path
	}
	return strings.ToLower(host) + "/" + path
}

// --- ticket ids from the branch ------------------------------------------

// branchID matches a branch named after a ticket: t-65-pinnable-labels → T-65.
var branchID = regexp.MustCompile(`(?i)^([a-z][a-z0-9]*)-([0-9]+)(?:-|$)`)

// branchTicket is the ticket the current branch is named after.
func branchTicket() (id, branch string, ok bool) {
	out, err := exec.Command("git", "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return "", "", false
	}
	branch = strings.TrimSpace(string(out))
	m := branchID.FindStringSubmatch(branch)
	if m == nil {
		return "", branch, false
	}
	return strings.ToUpper(m[1]) + "-" + m[2], branch, true
}

// ticketArg is the ticket a command means: its argument, else the one the
// branch is named after (said on stderr).
func ticketArg(args []string) (string, error) {
	if len(args) > 0 {
		return args[0], nil
	}
	id, branch, ok := branchTicket()
	if !ok {
		if branch != "" {
			return "", fmt.Errorf("no ticket id given, and branch %q isn't named after one (like t-12-fix-login)", branch)
		}
		return "", errors.New("no ticket id given (and not on a git branch to take it from)")
	}
	fmt.Fprintf(os.Stderr, "(%s from branch %s)\n", id, branch)
	return id, nil
}

// --- ticket ids from a merge commit (--merged) ----------------------------

var (
	// gitlabMerge and githubMerge match the default merge commit subjects:
	// "Merge branch 't-12-x' into 'main'", "Merge pull request #3 from o/t-12-x".
	gitlabMerge = regexp.MustCompile(`^Merge branch '([^']+)' into `)
	githubMerge = regexp.MustCompile(`^Merge pull request #[0-9]+ from [^/ ]+/(\S+)`)
	// subjectParens is a parenthesised group of ticket ids in a squash
	// subject, "(T-12)" or "(T-1, T-2)"; bare words like UTF-8 don't count.
	subjectParens = regexp.MustCompile(`\(([A-Z][A-Z0-9]*-[0-9]+(?:[ ,]+[A-Z][A-Z0-9]*-[0-9]+)*)\)`)
	subjectID     = regexp.MustCompile(`[A-Z][A-Z0-9]*-[0-9]+`)
)

// mergedIDs is the tickets a merge commit subject names, and how they were
// found: the merged branch of a GitLab or GitHub merge commit, else the
// parenthesised ids of a squash or fast-forward subject.
func mergedIDs(subject string) (ids []string, how string) {
	for _, re := range []*regexp.Regexp{gitlabMerge, githubMerge} {
		if m := re.FindStringSubmatch(subject); m != nil {
			branch := m[1]
			if i := strings.LastIndex(branch, "/"); i >= 0 {
				branch = branch[i+1:]
			}
			if b := branchID.FindStringSubmatch(branch); b != nil {
				if id := strings.ToUpper(b[1]) + "-" + b[2]; validID(id) {
					return []string{id}, "merged branch " + m[1]
				}
			}
			return nil, ""
		}
	}
	seen := map[string]bool{}
	for _, g := range subjectParens.FindAllStringSubmatch(subject, -1) {
		for _, id := range subjectID.FindAllString(g[1], -1) {
			if validID(id) && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	if ids == nil {
		return nil, ""
	}
	return ids, "commit subject"
}

// validID reports whether id is a well-formed ticket id (a prefix of at
// most model.MaxPrefix, a number from 1). The server refuses others as
// invalid, not not_found, which would fail the pipeline over a branch like
// documentation-1, so they aren't ticket ids here.
func validID(id string) bool {
	_, _, err := model.SplitID(id)
	return err == nil
}

// mergedTickets reads the subject of the commit at rev and the tickets it
// names (mergedIDs). sha is the commit's short hash.
func mergedTickets(rev string) (ids []string, how, sha, subject string, err error) {
	out, err := exec.Command("git", "log", "-1", "--format=%h%x00%s", rev, "--").Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return nil, "", "", "", fmt.Errorf("--merged=%s: %s", rev, strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, "", "", "", fmt.Errorf("--merged=%s: %w", rev, err)
	}
	sha, subject, _ = strings.Cut(strings.TrimRight(string(out), "\n"), "\x00")
	ids, how = mergedIDs(subject)
	return ids, how, sha, subject, nil
}
