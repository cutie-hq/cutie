package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// Every command prints text by default and the server's JSON with --json
// (T-76): text is non-empty and not JSON, --json parses. Writes get their
// own ticket per mode.
func TestCLIOutput(t *testing.T) {
	srvURL, tok := hostedEnv(t)
	dir := t.TempDir()
	qtIn(t, dir, nil, tok, "auth", "login", "--url", srvURL, "--token-stdin", "--project", "T").ok(t, "login")
	run := func(args ...string) result {
		t.Helper()
		return qtIn(t, dir, nil, "", args...).ok(t, strings.Join(args, " "))
	}
	n := 0
	newTicket := func(args ...string) string {
		t.Helper()
		n++
		run(append([]string{"new", "--json", fmt.Sprintf("title %d", n)}, args...)...)
		return fmt.Sprintf("T-%d", n)
	}
	both := func(args func() []string) {
		t.Helper()
		a := args()
		txt := run(a...)
		if strings.TrimSpace(txt.out) == "" || json.Valid([]byte(txt.out)) {
			t.Errorf("qt %s: want text, got %q", strings.Join(a, " "), txt.out)
		}
		a = args()
		js := run(append(a, "--json")...)
		if !json.Valid([]byte(js.out)) {
			t.Errorf("qt %s --json: not JSON: %q", strings.Join(a, " "), js.out)
		}
	}
	fixed := func(a ...string) func() []string { return func() []string { return a } }
	onNew := func(a ...string) func() []string {
		return func() []string {
			id := newTicket()
			out := make([]string, len(a))
			for i, s := range a {
				out[i] = strings.ReplaceAll(s, "ID", id)
			}
			return out
		}
	}
	claimed := func(a ...string) func() []string {
		return func() []string {
			id := newTicket()
			run("claim", id, "--json")
			out := make([]string, len(a))
			for i, s := range a {
				out[i] = strings.ReplaceAll(s, "ID", id)
			}
			return out
		}
	}

	both(fixed("new", "made", "-l", "area:cli"))
	n += 2
	both(fixed("auth", "status"))
	both(onNew("get", "ID"))
	both(onNew("edit", "ID", "--status", "in_progress"))
	both(claimed("heartbeat", "ID"))
	both(claimed("release", "ID"))
	both(onNew("advance", "ID"))
	both(onNew("done", "ID"))
	both(onNew("comment", "ID", "hello"))
	both(onNew("claim", "ID"))
	both(onNew("rm", "ID", "--yes"))
	both(onNew("history", "ID"))
	both(onNew("plan", "ID"))
	both(fixed("ls"))
	both(fixed("ls", "--fields", "id,title"))
	both(onNew("comment", "add", "ID", "hello"))
	both(fixed("label", "ls"))
	both(fixed("project", "ls"))
	both(fixed("status", "ls"))
	both(fixed("workspace", "show"))
	both(fixed("workspace", "stats"))
	np := 0
	both(func() []string { np++; return []string{"project", "add", "P" + string(rune('A'+np)), "p"} })
	batch := `[{"op":"create","ref":"$a","project":"T","title":"b1"},{"op":"comment","id":"$a","body":"x"},{"op":"complete","id":"$a"}]`
	for _, js := range []bool{false, true} {
		args := []string{"batch"}
		if js {
			args = append(args, "--json")
		}
		r := qtIn(t, dir, nil, batch, args...).ok(t, "batch")
		n++
		if js != json.Valid([]byte(r.out)) {
			t.Errorf("batch json=%v: %q", js, r.out)
		}
		if !js {
			want := fmt.Sprintf("created T-%d\ncommented on T-%d (comment ", n, n)
			if !strings.HasPrefix(r.out, want) || !strings.Contains(r.out, fmt.Sprintf("T-%d → done", n)) || !strings.HasSuffix(r.out, fmt.Sprintf("refs: $a=T-%d\n", n)) {
				t.Errorf("batch: %q", r.out)
			}
		}
	}
	// Deleting a comment.
	id := newTicket()
	c := run("comment", id, "bye", "--json")
	var cr struct{ Comment uint64 }
	_ = json.Unmarshal([]byte(c.out), &cr)
	if r := run("comment", "rm", id, fmt.Sprint(cr.Comment), "--yes"); r.out != fmt.Sprintf("deleted comment %d on %s\n", cr.Comment, id) {
		t.Errorf("comment rm: %q", r.out)
	}

	// The exact shapes the ticket names.
	dep := newTicket("-p", "1", "-l", "kind:bug")
	blocked := newTicket("-d", dep)
	if r := run("get", blocked); !regexp.MustCompile(`^`+blocked+` \[\w+\] p2 v1  title \d+\n`).MatchString(r.out) || !strings.Contains(r.out, "\ndepends on: "+dep+" (blocked by "+dep+")\n") {
		t.Errorf("get: %q", r.out)
	}
	if r := run("get", dep, "-f", "id,title"); !regexp.MustCompile(`^` + dep + `  title \d+\n$`).MatchString(r.out) {
		t.Errorf("get -f id,title: %q", r.out)
	}
	if r := run("edit", dep, "--status", "in_progress", "--assignee", "me"); r.out != dep+" updated: status, assignee (v2)\n" {
		t.Errorf("edit: %q", r.out)
	}
	if r := run("edit", dep, "--assignee", "me"); r.out != dep+" unchanged (v2)\n" {
		t.Errorf("no-op edit: %q", r.out)
	}
	// Links: a ticket or a URL, added and removed by TYPE=TARGET.
	mr := "https://git.example.com/g/r/-/merge_requests/9"
	linked := newTicket("--link", "relates="+dep)
	if r := run("edit", linked, "--add-link", "mr="+mr, "--rm-link", "relates="+dep); r.out != linked+" updated: links (v2)\n" {
		t.Errorf("edit links: %q", r.out)
	}
	if r := run("get", linked); !strings.Contains(r.out, "\nlinks: mr "+mr+"\n") {
		t.Errorf("get links: %q", r.out)
	}
	held := newTicket()
	run("claim", held)
	if r := run("advance", held, "--to", "in_review", "--hold"); !regexp.MustCompile(`^` + held + ` → in_review \(v2\)\nheld by \S+ in in_review until \d\d:\d\d:\d\d\n$`).MatchString(r.out) {
		t.Errorf("advance --hold: %q", r.out)
	}
	if r := run("done", dep); r.out != dep+" → done (v3)\nunblocked: "+blocked+"\n" {
		t.Errorf("done: %q", r.out)
	}
	if r := run("history", dep); !regexp.MustCompile(`(?m)^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d ` + dep + ` root updated status=done`).MatchString(r.out) {
		t.Errorf("history: %q", r.out)
	}
	if r := run("workspace", "show"); !strings.Contains(r.out, "\nstatuses: backlog(todo), todo(todo), in_progress(active), in_review(active), done(done), cancelled(cancelled)\n") {
		t.Errorf("workspace show: %q", r.out)
	}
	if r := run("ls", "--fields", "id,title", "--limit", "2"); r.out != "T-1  made\nT-2  made\n" || !strings.HasPrefix(r.err, "(2 of ") || !strings.Contains(r.err, "; next: --cursor ") {
		t.Errorf("ls --fields: %q %q", r.out, r.err)
	}
	// Refused: says why for each, leases nothing, still exits 0.
	dep2 := newTicket()
	blocked2 := newTicket("-d", dep2)
	if r := run("claim", blocked2, dep2); !strings.HasPrefix(r.out, "not claimed (nothing leased):\n  "+blocked2+": ") {
		t.Errorf("refused claim: %q", r.out)
	}
	for i := 0; ; i++ {
		r := run("claim", "--next", "--ttl", "1m")
		if r.out == "nothing to claim\n" {
			break
		}
		if i > 100 || !strings.HasPrefix(r.out, "T-") || !strings.Contains(r.out, "\nlease: root (") {
			t.Fatalf("claim --next: %q", r.out)
		}
	}
}
