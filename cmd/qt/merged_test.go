package main

import (
	"fmt"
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
