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

	"github.com/cutie-hq/cutie/internal/client"
	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/model"
)

// target is the board a command talks to, resolved once per run.
type target struct {
	local      bool
	db         string // local: the board's .cutie/db
	as         string // local: the actor (X-Cutie-As)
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
var errNoBoard = errors.New("no cutie board here: run qt init to create one next to the repo, or qt auth login to use a server")

// resolveTarget finds the board, first match wins:
//  1. --global: the global login (CUTIE_URL / CUTIE_TOKEN override its fields);
//  2. CUTIE_URL / CUTIE_TOKEN (a server) or CUTIE_DB (a local board); in a CI job,
//     CUTIE_URL with no CUTIE_TOKEN exchanges the job's OIDC token (ciIdentity);
//  3. a .cutie/db found from the working directory (findLocalDB): a local file
//     wins over the login;
//  4. the repo's project mapping plus the global login;
//  5. the global login with its default project.
//
// A local board reads nothing from the global config: the repos mapping and
// the login's default project describe projects on the login's server.
//
// Nothing found is errNoBoard.
func resolveTarget() (*target, error) {
	envURL, envTok, envDB := os.Getenv("CUTIE_URL"), os.Getenv("CUTIE_TOKEN"), os.Getenv("CUTIE_DB")
	hostedEnv := envURL != "" || envTok != ""
	via := ""
	switch {
	case globalFlag:
		via = "--global"
	case envDB != "" && hostedEnv:
		return nil, errors.New("CUTIE_DB names a local board and CUTIE_URL/CUTIE_TOKEN a server: unset one")
	case envDB != "":
		db, err := canonDB(envDB)
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(db); err != nil {
			return nil, fmt.Errorf("CUTIE_DB=%s: no board there (qt init --path %s creates one)", envDB, filepath.Dir(db))
		}
		return localTarget(db, "CUTIE_DB")
	case hostedEnv:
		via = "CUTIE_URL/CUTIE_TOKEN"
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
		as = os.Getenv("CUTIE_AS")
	}
	if as == "" {
		as = fallbackActor()
	}
	if err := control.ValidPrincipal(as); err != nil {
		return nil, fmt.Errorf("actor %q (--as, CUTIE_AS or $USER): use 1-64 of a-z 0-9 - _ ., not me, - or system", as)
	}
	db, err := canonDB(db)
	if err != nil {
		return nil, err
	}
	return &target{local: true, db: db, as: as, via: via}, nil
}

// hostedTarget is the global login, with CUTIE_URL / CUTIE_TOKEN overriding.
func hostedTarget(g *globalConfig, via string) (*target, error) {
	if asFlag != "" {
		if !asOnlyLocal {
			return nil, errors.New("--as works only on a local board: on a server the token is the identity")
		}
		fmt.Fprintf(os.Stderr, "qt: --as %s ignored: this repo uses a server, where the token is the identity\n", asFlag)
	}
	envURL, envTok := os.Getenv("CUTIE_URL"), os.Getenv("CUTIE_TOKEN")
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

// findLocalDB looks for a .cutie/db from the working directory up. Inside a
// git repo the walk stops at the work tree's top and then tries the main
// checkout, so a linked worktree uses the main checkout's board and a
// stray .cutie/db above the repo never captures it. Outside git it walks to /.
// db is "" when none is found. A .cutie/ that holds board files but no db is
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

// halfBoard is an error when dir's .cutie/ has no db but holds a board's
// other files (a deleted or half-made board). A .cutie/ that is empty or
// holds only other things (make run's .cutie/run) is not a board.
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
	// Clean: git on Windows prints C:/x/y, which must compare equal to
	// filepath's C:\x\y.
	return gitRepo{top: filepath.Clean(lines[0]), common: filepath.Clean(lines[1])}, true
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
	if ids = subjectIDs(subject); ids == nil {
		return nil, ""
	}
	return ids, "commit subject"
}

// subjectIDs is the ticket ids in parentheses in a commit subject, each
// once, in order.
func subjectIDs(subject string) (ids []string) {
	seen := map[string]bool{}
	for _, g := range subjectParens.FindAllStringSubmatch(subject, -1) {
		for _, id := range subjectID.FindAllString(g[1], -1) {
			if validID(id) && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// validID reports whether id is a well-formed ticket id (a prefix of at
// most model.MaxPrefix, a number from 1). The server refuses others as
// invalid, not not_found, which would fail the pipeline over a branch like
// documentation-1, so they aren't ticket ids here.
func validID(id string) bool {
	_, _, err := model.SplitID(id)
	return err == nil
}

// mergedID is a ticket --merged found, and where: "merged branch t-1-x of
// abc1234", "commit def5678 in merge abc1234" or "commit subject of
// abc1234".
type mergedID struct{ id, from string }

// mergedTickets is the tickets the commits at rev bring in, each once, in
// order, and what to name when there are none. rev is a commit, or a range
// from..to whose commits along to's first parents are each read (a push of
// several merges). An empty or all-zero from, which CI gives on a branch's
// first push or a manual run, reads to alone; an empty to is HEAD.
func mergedTickets(rev string) (found []mergedID, none string, err error) {
	from, to, isRange := strings.Cut(rev, "..")
	if !isRange {
		return commitTickets(rev, rev, "")
	}
	if to == "" {
		to = "HEAD"
	}
	if strings.Trim(from, "0") == "" {
		return commitTickets(rev, to, "")
	}
	if err := exec.Command("git", "rev-parse", "--verify", "--quiet", from+"^{commit}").Run(); err != nil {
		return nil, "", fmt.Errorf("--merged=%s: commit %s isn't in this clone; a range needs the history back to it (GitLab: GIT_DEPTH: 0, GitHub: fetch-depth: 0)", rev, from)
	}
	out, err := gitMerged(rev, "rev-list", "--first-parent", "--reverse", from+".."+to, "--")
	if err != nil {
		return nil, "", err
	}
	seen := map[string]bool{}
	for _, c := range strings.Fields(out) {
		f, _, err := commitTickets(rev, c, from)
		if err != nil {
			return nil, "", err
		}
		for _, m := range f {
			if !seen[m.id] {
				seen[m.id] = true
				found = append(found, m)
			}
		}
	}
	return found, rev, nil
}

// commitTickets is the tickets one commit brings in: mergedIDs of its
// subject and, for a merge, the parenthesised ids in the subjects of the
// commits it merges (rev^1..rev^2, so never main's, even when main was
// merged into the branch). A range's start, since, is excluded too: a
// merge whose first parent is the branch (a pull merge on main, or a
// fast-forwarded sync merge) would otherwise read what main already had.
// none is the commit's short hash and subject. label is the --merged
// value, for errors.
func commitTickets(label, rev, since string) (found []mergedID, none string, err error) {
	out, err := gitMerged(label, "log", "-1", "--format=%h%x00%p%x00%s", rev, "--")
	if err != nil {
		return nil, "", err
	}
	f := strings.SplitN(strings.TrimRight(out, "\n"), "\x00", 3)
	sha, parents, subject := f[0], strings.Fields(f[1]), f[2]
	seen := map[string]bool{}
	add := func(ids []string, from string) {
		for _, id := range ids {
			if !seen[id] {
				seen[id] = true
				found = append(found, mergedID{id, from})
			}
		}
	}
	ids, how := mergedIDs(subject)
	add(ids, how+" of "+sha)
	if len(parents) == 2 {
		if sh, _ := gitMerged(label, "rev-parse", "--is-shallow-repository"); strings.TrimSpace(sh) == "true" {
			fmt.Fprintf(os.Stderr, "qt: %s is a merge, but this clone is shallow: only its subject is read, not the commits it merges (fetch the full history: GitLab GIT_DEPTH: 0, GitHub fetch-depth: 0)\n", sha)
		} else {
			args := []string{"log", "--reverse", "--format=%h%x00%s", rev + "^1.." + rev + "^2"}
			if since != "" {
				args = append(args, "^"+since)
			}
			out, err := gitMerged(label, append(args, "--")...)
			if err != nil {
				return nil, "", err
			}
			for line := range strings.Lines(out) {
				h, s, _ := strings.Cut(strings.TrimRight(line, "\n"), "\x00")
				add(subjectIDs(s), "commit "+h+" in merge "+sha)
			}
		}
	}
	return found, fmt.Sprintf("%s %q", sha, subject), nil
}

// gitMerged runs git for --merged=label, failing with git's own message.
func gitMerged(label string, args ...string) (string, error) {
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return "", fmt.Errorf("--merged=%s: %s", label, strings.TrimSpace(string(ee.Stderr)))
		}
		return "", fmt.Errorf("--merged=%s: %w", label, err)
	}
	return string(out), nil
}
