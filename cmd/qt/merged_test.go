package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The subject shapes --merged reads (T-102): a GitLab or GitHub merge
// commit names the merged branch; a squash or fast-forward names its
// tickets in parentheses.
func TestMergedIDs(t *testing.T) {
	for _, c := range []struct {
		subject string
		want    []string
	}{
		{"Merge branch 't-12-foo' into 'main'", []string{"T-12"}},
		{"Merge branch 'crm-3' into 'main'", []string{"CRM-3"}},
		{"Merge pull request #7 from octo/t-12-foo", []string{"T-12"}},
		{"Merge pull request #7 from octo/feature/t-12-foo", []string{"T-12"}},
		{"Merge branch 'main' into 't-12-foo'", nil},            // a sync merge names no ticket
		{"Merge branch 'release-notes' into 'main'", nil},       // not a ticket branch, no fallback
		{"Merge branch 'documentation-1' into 'main'", nil},     // prefix too long to be one
		{"fix(cli): strip the path (T-122)", []string{"T-122"}}, // squash
		{"feat: links (T-1, T-2) and more (T-1)", []string{"T-1", "T-2"}},
		{"fix: reset (T-0) (REFACTORING-2, T-3)", []string{"T-3"}}, // malformed ids are dropped
		{"fix UTF-8 decoding", nil},                                // bare words are not ids
		{"fix (see T-4 later)", nil},
		{"chore: bump deps (#12)", nil},
		{"", nil},
	} {
		if got, _ := mergedIDs(c.subject); !slices.Equal(got, c.want) {
			t.Errorf("mergedIDs(%q) = %v, want %v", c.subject, got, c.want)
		}
	}
}

// qt done/advance --merged against real git repos and a real server.
func TestDoneMerged(t *testing.T) {
	srvURL, tok := hostedEnv(t)
	repo := newRepo(t, "")
	qtIn(t, repo, nil, tok, "auth", "login", "--url", srvURL, "--token-stdin", "--project", "T").ok(t, "login")
	run := func(args ...string) result {
		t.Helper()
		return qtIn(t, repo, nil, "", args...)
	}
	n := 0
	newTicket := func(args ...string) string {
		t.Helper()
		n++
		run(append([]string{"new", "--json", fmt.Sprintf("title %d", n)}, args...)...).ok(t, "new")
		return fmt.Sprintf("T-%d", n)
	}
	status := func(id string) string {
		t.Helper()
		out := run("get", id).ok(t, "get").out
		_, rest, _ := strings.Cut(out, "[")
		s, _, _ := strings.Cut(rest, "]")
		return s
	}
	// merge merges a new branch into main with a GitLab-style subject.
	merge := func(branch, subject string) {
		t.Helper()
		git(t, repo, "checkout", "-q", "-b", branch)
		git(t, repo, "commit", "-q", "--allow-empty", "-m", "work")
		git(t, repo, "checkout", "-q", "main")
		git(t, repo, "merge", "-q", "--no-ff", "-m", subject, branch)
	}

	// GitLab merge commit: completes the ticket and reports what it unblocked.
	dep := newTicket()
	blocked := newTicket("-d", dep)
	merge("t-1-first", "Merge branch 't-1-first' into 'main'")
	r := run("done", "--merged").ok(t, "done --merged")
	if r.out != dep+" → done (v2)\nunblocked: "+blocked+"\n" || !strings.Contains(r.err, "(T-1 from merged branch t-1-first of ") {
		t.Errorf("done --merged: out %q err %q", r.out, r.err)
	}
	// A rerun (pipeline retry) is a no-op.
	if r := run("done", "--merged").ok(t, "rerun"); r.out != dep+" unchanged (v2)\n" {
		t.Errorf("rerun: %q", r.out)
	}

	// GitHub merge commit, with advance --to.
	review := newTicket()
	merge("t-3-review", "Merge pull request #9 from octo/t-3-review")
	if r := run("advance", "--merged", "--to", "in_review").ok(t, "advance --merged"); r.out != review+" → in_review (v2)\n" {
		t.Errorf("advance --merged: %q", r.out)
	}

	// Squash: ids from the subject only, never the body.
	sq1, sq2, inBody := newTicket(), newTicket(), newTicket()
	git(t, repo, "commit", "-q", "--allow-empty", "-m", fmt.Sprintf("fix(cli): squash (%s, %s)", sq1, sq2), "-m", "filed "+inBody+" for later ("+inBody+")")
	if r := run("done", "--merged").ok(t, "squash"); r.out != sq1+" → done (v2)\n"+sq2+" → done (v2)\n" {
		t.Errorf("squash: %q", r.out)
	}
	if s := status(inBody); s != "backlog" && s != "todo" {
		t.Errorf("%s from the body moved to %s", inBody, s)
	}

	// --merged=<rev> names an earlier commit; an id the board lacks is a
	// note, exit 0.
	other := newTicket()
	git(t, repo, "commit", "-q", "--allow-empty", "-m", fmt.Sprintf("fix: thing (%s, T-999)", other))
	git(t, repo, "commit", "-q", "--allow-empty", "-m", "docs: no ticket here")
	r = run("done", "--merged=HEAD~1").ok(t, "--merged=HEAD~1")
	if r.out != other+" → done (v2)\n" || !strings.Contains(r.err, "T-999 isn't on this board; skipped") {
		t.Errorf("--merged=HEAD~1: out %q err %q", r.out, r.err)
	}

	// No ticket in HEAD: a note, exit 0, nothing changes.
	untouched := newTicket()
	r = run("done", "--merged").ok(t, "no ticket")
	if r.out != "" || !strings.Contains(r.err, `no ticket in `) || !strings.Contains(r.err, `"docs: no ticket here"; nothing to do`) {
		t.Errorf("no ticket: out %q err %q", r.out, r.err)
	}
	if s := status(untouched); s == "done" {
		t.Errorf("%s completed by a non-ticket merge", untouched)
	}

	// An id with --merged is a usage error, and the space form of a rev
	// (which parses as an id) is told to use --merged=<rev>.
	for _, args := range [][]string{{"done", untouched, "--merged"}, {"done", "--merged", "HEAD~1"}} {
		r := run(args...)
		if r.code == 0 || !strings.Contains(r.err, "use --merged=<rev>") {
			t.Errorf("qt %s: exit %d, err %q", strings.Join(args, " "), r.code, r.err)
		}
	}
	if s := status(untouched); s == "done" {
		t.Errorf("%s completed by a usage error", untouched)
	}
	// advance --merged without --to would move the ticket again on a retry.
	if r := run("advance", "--merged=HEAD~1"); r.code == 0 || !strings.Contains(r.err, "needs --to") {
		t.Errorf("advance --merged without --to: exit %d, err %q", r.code, r.err)
	}
	if s := status(other); s != "done" {
		t.Errorf("%s moved to %s by advance --merged without --to", other, s)
	}
}

// A merge completes every ticket it brings in, and a range every merge in
// it (T-137), against real git repos and a real server.
func TestDoneMergedEveryTicket(t *testing.T) {
	srvURL, tok := hostedEnv(t)
	repo := newRepo(t, "")
	qtIn(t, repo, nil, tok, "auth", "login", "--url", srvURL, "--token-stdin", "--project", "T").ok(t, "login")
	run := func(dir string, args ...string) result {
		t.Helper()
		return qtIn(t, dir, nil, "", args...)
	}
	n := 0
	newTicket := func() string {
		t.Helper()
		n++
		run(repo, "new", "--json", fmt.Sprintf("title %d", n)).ok(t, "new")
		return fmt.Sprintf("T-%d", n)
	}
	status := func(id string) string {
		t.Helper()
		out := run(repo, "get", id).ok(t, "get").out
		_, rest, _ := strings.Cut(out, "[")
		s, _, _ := strings.Cut(rest, "]")
		return s
	}
	commit := func(subject string) {
		t.Helper()
		git(t, repo, "commit", "-q", "--allow-empty", "-m", subject)
	}
	// merge merges a branch named after branchTicket, with one commit per
	// subject, into main with a GitLab subject.
	merge := func(branchTicket string, subjects ...string) {
		t.Helper()
		branch := strings.ToLower(branchTicket) + "-x"
		git(t, repo, "checkout", "-q", "-b", branch)
		for _, s := range subjects {
			commit(s)
		}
		git(t, repo, "checkout", "-q", "main")
		git(t, repo, "merge", "-q", "--no-ff", "-m", "Merge branch '"+branch+"' into 'main'", branch)
	}
	done := func(ids ...string) string {
		var b strings.Builder
		for _, id := range ids {
			b.WriteString(id + " → done (v2)\n")
		}
		return b.String()
	}

	// The branch's commits name a second ticket: both complete, once each,
	// and each source is named.
	a, b := newTicket(), newTicket()
	merge(a, "feat: one ("+a+")", "feat: two ("+b+", "+a+")")
	r := run(repo, "done", "--merged").ok(t, "multi-ticket merge")
	if r.out != done(a, b) || !strings.Contains(r.err, "("+a+" from merged branch t-1-x of ") || !strings.Contains(r.err, "("+b+" from commit ") || !strings.Contains(r.err, " in merge ") {
		t.Errorf("multi-ticket merge: out %q err %q", r.out, r.err)
	}

	// Main merged into the branch first: main's commits aren't collected.
	c, onMain := newTicket(), newTicket()
	git(t, repo, "checkout", "-q", "-b", "t-3-x")
	commit("feat: three (" + c + ")")
	git(t, repo, "checkout", "-q", "main")
	commit("fix: on main (" + onMain + ")")
	git(t, repo, "checkout", "-q", "t-3-x")
	git(t, repo, "merge", "-q", "--no-ff", "-m", "Merge branch 'main' into 't-3-x'", "main")
	git(t, repo, "checkout", "-q", "main")
	git(t, repo, "merge", "-q", "--no-ff", "-m", "Merge branch 't-3-x' into 'main'", "t-3-x")
	if r := run(repo, "done", "--merged").ok(t, "main merged in"); r.out != done(c) {
		t.Errorf("main merged in: %q", r.out)
	}
	if s := status(onMain); s == "done" {
		t.Errorf("%s, on main, completed by a merge that only synced it", onMain)
	}

	// A push of two merges: the range completes both merges' tickets.
	start := git(t, repo, "rev-parse", "HEAD")
	d, e, f := newTicket(), newTicket(), newTicket()
	merge(d, "feat: d ("+d+")")
	merge(e, "feat: e ("+e+")", "feat: f ("+f+")")
	if r := run(repo, "done", "--merged="+start+"..HEAD").ok(t, "range"); r.out != done(d, e, f) {
		t.Errorf("range: %q", r.out)
	}

	// A range never reads what main had before it, even through a merge
	// whose first parent is the branch (a fast-forwarded sync merge, or a
	// pull merge on main).
	k, before := newTicket(), newTicket()
	kb := strings.ToLower(k) + "-x"
	git(t, repo, "checkout", "-q", "-b", kb)
	commit("feat: k (" + k + ")")
	git(t, repo, "checkout", "-q", "main")
	commit("fix: pushed earlier (" + before + ")")
	start = git(t, repo, "rev-parse", "HEAD")
	git(t, repo, "checkout", "-q", kb)
	git(t, repo, "merge", "-q", "--no-ff", "-m", "Merge branch 'main' into '"+kb+"'", "main")
	git(t, repo, "checkout", "-q", "main")
	git(t, repo, "merge", "-q", "--ff-only", kb)
	if r := run(repo, "done", "--merged="+start+"..HEAD").ok(t, "ff sync merge"); r.out != done(k) {
		t.Errorf("ff sync merge: %q", r.out)
	}
	if s := status(before); s == "done" {
		t.Errorf("%s, on main before the push, completed by the range", before)
	}

	// A zero or empty start (first push, manual run) reads the tip alone.
	for _, from := range []string{strings.Repeat("0", 40), ""} {
		g, h := newTicket(), newTicket()
		merge(g, "feat: g ("+g+")")
		merge(h, "feat: h ("+h+")")
		if r := run(repo, "done", "--merged="+from+"..HEAD").ok(t, "zero start"); r.out != done(h) {
			t.Errorf("--merged=%s..HEAD: %q", from, r.out)
		}
		if s := status(g); s == "done" {
			t.Errorf("--merged=%s..HEAD completed %s, before the tip", from, g)
		}
	}

	// A start the clone doesn't have is an error, not a silent skip.
	if r := run(repo, "done", "--merged="+strings.Repeat("a", 40)+"..HEAD"); r.code == 0 || !strings.Contains(r.err, "isn't in this clone") {
		t.Errorf("unknown start: exit %d, err %q", r.code, r.err)
	}

	// A shallow clone (like fetch-depth: 2) reads the merge's subject only,
	// and says so.
	i, j := newTicket(), newTicket()
	merge(i, "feat: i ("+j+")")
	shallow := filepath.Join(t.TempDir(), "shallow")
	git(t, repo, "clone", "-q", "--depth", "2", "file:///"+strings.TrimPrefix(filepath.ToSlash(repo), "/"), shallow)
	r = run(shallow, "done", "--merged").ok(t, "shallow")
	if r.out != done(i) || !strings.Contains(r.err, "this clone is shallow") {
		t.Errorf("shallow: out %q err %q", r.out, r.err)
	}
	if s := status(j); s == "done" {
		t.Errorf("%s completed from a shallow clone", j)
	}
}
