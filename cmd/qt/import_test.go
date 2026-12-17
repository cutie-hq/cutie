package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// exported decodes qt export's JSON lines.
func exported(t *testing.T, out string) []map[string]any {
	t.Helper()
	var lines []map[string]any
	dec := json.NewDecoder(strings.NewReader(out))
	for dec.More() {
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			t.Fatalf("export: %v\n%s", err, out)
		}
		lines = append(lines, m)
	}
	return lines
}

// qt export on a local board, then qt import into a hosted workspace,
// reproduces the project: the same numbers (a deleted ticket's gap
// included), parents, dependencies (so ready matches), labels, links,
// statuses and comments; references to higher numbers land once their
// target exists. A re-run imports nothing (T-238).
func TestImportLocalToHosted(t *testing.T) {
	repo, _ := initBoard(t)
	as := func(who string, args ...string) result {
		t.Helper()
		return qtIn(t, repo, nil, "", append(args, "--as", who)...).ok(t, strings.Join(args, " "))
	}
	as("anna", "new", "Epic", "-l", "kind:epic", "--link", "mr=https://example.com/mr/1")                 // T-1
	as("anna", "new", "Session API", "--assignee", "anna", "-p", "1", "-b", "Done when: it works")        // T-2
	as("bob", "new", "Login form", "--parent", "T-1", "--dep", "T-2", "-l", "area:web", "-l", "kind:bug") // T-3
	as("anna", "new", "Scratch")                                                                          // T-4, deleted below
	as("bob", "new", "Token store", "--status", "done")                                                   // T-5
	as("anna", "new", "Old idea", "--status", "cancelled")                                                // T-6
	as("anna", "new", "Ops follow-up", "--assignee", "bob")                                               // T-7
	// T-2 points forward: a dependency, a parent and a link to later tickets.
	as("anna", "edit", "T-2", "--add-dep", "T-7", "--parent", "T-6", "--add-link", "relates=T-5")
	as("bob", "comment", "T-3", "first try failed")
	as("bob", "comment", "T-3", "--outcome", "passed", "works now")
	as("anna", "rm", "T-4", "--yes")
	src := exported(t, as("anna", "export", "--project", "T").out)
	if len(src) != 6 {
		t.Fatalf("source export: %d lines", len(src))
	}

	srvURL, tok := hostedEnv(t)
	qtIn(t, repo, nil, tok, "auth", "login", "--url", srvURL, "--token-stdin").ok(t, "login")
	file := filepath.Join(repo, "board.jsonl")
	qtIn(t, repo, nil, "", "export", "--project", "T", "-o", file).ok(t, "export -o")
	hosted := func(args ...string) result {
		t.Helper()
		return qtIn(t, repo, nil, "", append([]string{"--global"}, args...)...)
	}

	// anna and bob are local actors, not members of the server.
	r := hosted("import", file, "--project", "T", "--dry-run").ok(t, "dry run")
	for _, want := range []string{
		"would import 6 tickets (T-1..T-7), 2 comments in 1 batch\n",
		"status cancelled → cancelled (1)\n", "status todo → todo (4)\n",
		"unassigned: anna (1 tickets): not a member of the destination; map with --map-user anna=<member>\n",
	} {
		if !strings.Contains(r.out, want) {
			t.Fatalf("dry run lacks %q:\n%s", want, r.out)
		}
	}
	if out := hosted("export", "--project", "T").ok(t, "export").out; out != "" {
		t.Fatalf("the dry run wrote: %s", out)
	}

	r = hosted("import", file, "--project", "T", "--map-user", "anna=root,bob=-").ok(t, "import")
	if r.out != "imported 6 tickets (T-1..T-7), 2 comments in 1 batch\n" {
		t.Fatalf("import: %q", r.out)
	}
	dst := exported(t, hosted("export", "--project", "T").ok(t, "export").out)
	if len(dst) != len(src) {
		t.Fatalf("%d tickets, want %d", len(dst), len(src))
	}
	// Mapped names become the member; unmapped ones (bob) keep their name,
	// as reporter and comment author, though not as assignee.
	person := map[any]any{"anna": "root", "bob": "bob"}
	same := []string{"id", "title", "body", "status", "category", "priority", "labels", "parent", "depends_on", "links", "created_at"}
	for i, s := range src {
		d := dst[i]
		for _, k := range same {
			if !reflect.DeepEqual(s[k], d[k]) {
				t.Errorf("%s %s: %v, want %v", s["id"], k, d[k], s[k])
			}
		}
		if want := map[any]any{"anna": "root", "bob": nil, nil: nil}[s["assignee"]]; d["assignee"] != want {
			t.Errorf("%s assignee %v, want %v", s["id"], d["assignee"], want)
		}
		if d["reporter"] != person[s["reporter"]] {
			t.Errorf("%s reporter %v, want %v", s["id"], d["reporter"], person[s["reporter"]])
		}
		imp, _ := d["meta"].(map[string]any)["import"].(map[string]any)
		if fmt.Sprint(imp) != fmt.Sprintf("map[created_at:%s id:%s source:cutie]", s["created_at"], s["id"]) {
			t.Errorf("%s meta.import %v", s["id"], imp)
		}
		sc, _ := s["comments"].([]any)
		dc, _ := d["comments"].([]any)
		if len(sc) != len(dc) {
			t.Fatalf("%s: %d comments, want %d", s["id"], len(dc), len(sc))
		}
		for j := range sc {
			c, got := sc[j].(map[string]any), dc[j].(map[string]any)
			body := c["body"].(string)
			if c["outcome"] != nil { // an old outcome stays text, never live
				body = fmt.Sprintf("Outcome: %s\n\n%s", c["outcome"], body)
			}
			if got["body"] != body || got["outcome"] != nil || got["author"] != person[c["author"]] || got["created_at"] != c["created_at"] {
				t.Errorf("%s comment %d: %v, from %v", s["id"], j, got, c)
			}
		}
	}
	// The event log still says the importer did it.
	if r := hosted("history", "T-3").ok(t, "history"); !strings.Contains(r.out, " T-3 root created ") || !strings.Contains(r.out, " T-3 root commented: ") {
		t.Errorf("history: %s", r.out)
	}
	ids := regexp.MustCompile(`T-\d+`)
	localReady := ids.FindAllString(qtIn(t, repo, nil, "", "ls", "--ready").ok(t, "ls").out, -1)
	hostedReady := ids.FindAllString(hosted("ls", "--ready", "--project", "T").ok(t, "ls").out, -1)
	if !reflect.DeepEqual(localReady, hostedReady) || len(localReady) == 0 {
		t.Fatalf("ready: hosted %v, local %v", hostedReady, localReady)
	}

	// A re-run finds every ticket by meta.import and writes nothing.
	r = hosted("import", file, "--project", "T", "--map-user", "anna=root,bob=-").ok(t, "re-run")
	if r.out != "imported 0 tickets, 0 comments in 0 batches; skipped 6 already imported\n" {
		t.Fatalf("re-run: %q", r.out)
	}
	// Numbers are kept, so a project with higher numbers refuses them.
	hosted("new", "--project", "OPS", "x").ok(t, "new OPS-1")
	hosted("new", "--project", "OPS", "y").ok(t, "new OPS-2")
	if r := hosted("import", file, "--project", "OPS", "--map-user", "anna=root,bob=-"); r.code == 0 || !strings.Contains(r.err, "OPS already has tickets up to OPS-2, and numbers are kept: T-1, T-2 would collide") {
		t.Fatalf("collision: %+v", r)
	}
	// Into a fresh local board as well, where qt admin verify replays the
	// log: the carried reporters, authors and times reproduce the tables.
	repo2 := newRepo(t, "")
	qtIn(t, repo2, nil, "", "init", "--yes").ok(t, "init 2")
	t.Cleanup(func() { stopDaemon(boardDB(repo2)) })
	qtIn(t, repo2, nil, "", "import", file, "--project", "T", "--as", "importer").ok(t, "import local")
	if r := qtIn(t, repo2, nil, "", "get", "T-3", "-f", "reporter,comments", "--json").ok(t, "get"); !strings.Contains(r.out, `"reporter": "bob"`) || !strings.Contains(r.out, `"author": "bob"`) {
		t.Fatalf("local import: %s", r.out)
	}
	qtIn(t, repo2, nil, "", "admin", "verify").ok(t, "verify")

	b, _ := os.ReadFile(file)
	two := string(b) + strings.Replace(strings.SplitN(string(b), "\n", 2)[0], `"id":"T-1"`, `"id":"OPS-1"`, 1) + "\n"
	if r := qtIn(t, repo, nil, two, "--global", "import", "--project", "T"); r.code == 0 || !strings.Contains(r.err, "the source holds tickets of 2 projects (OPS, T): import one project at a time") {
		t.Fatalf("two projects: %+v", r)
	}
	// A missing project's hint reaches the same server as the import.
	if r := hosted("import", file, "--project", "NEW"); r.code == 0 || !strings.Contains(r.err, "create it first, e.g. qt --global project add NEW <name>") {
		t.Fatalf("missing project: %+v", r)
	}
}

// A --map-* source given two different destinations is refused, not
// settled by whichever came last; the same pair twice is fine.
func TestImportPairs(t *testing.T) {
	if _, err := pairs("--map-user", []string{"anna=anna.k", "anna=bob"}); err == nil || err.Error() != "--map-user maps anna to both anna.k and bob" {
		t.Fatalf("conflict: %v", err)
	}
	if m, err := pairs("--map-user", []string{"anna=anna.k", " anna = anna.k"}); err != nil || len(m) != 1 || m["anna"] != "anna.k" {
		t.Fatalf("repeat: %v %v", m, err)
	}
}
