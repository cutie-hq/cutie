package mcp_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brendanstennett/quick-ticket/internal/api"
	"github.com/brendanstennett/quick-ticket/internal/control"
	"github.com/brendanstennett/quick-ticket/internal/mcp"
	"github.com/brendanstennett/quick-ticket/internal/model"
	"github.com/brendanstennett/quick-ticket/internal/skills"
	"github.com/brendanstennett/quick-ticket/internal/tenant"
	embedded "github.com/brendanstennett/quick-ticket/skills"
)

func session(t *testing.T, scope model.Scope) *sdk.ClientSession {
	t.Helper()
	dir := t.TempDir()
	ctl, err := control.Open(filepath.Join(dir, "system.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ctl.Close() })
	reg, err := tenant.NewRegistry(dir, tenant.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.Close() })
	w, _ := ctl.CreateWorkspace("acme")
	tok, _, _ := ctl.CreateToken(w.ID, "reader", scope)
	svc := &api.Service{Ctl: ctl, Reg: reg}
	srv := httptest.NewServer((&api.Server{Svc: svc, MCP: mcp.Handler(svc, nil)}).Handler())
	t.Cleanup(srv.Close)
	client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
	sess, err := client.Connect(context.Background(), &sdk.StreamableClientTransport{
		Endpoint:   srv.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearer{tok, http.DefaultTransport}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess
}

type skillsHead struct {
	How    string `json:"how"`
	Skills []struct {
		Name  string   `json:"name"`
		State string   `json:"state"`
		Files []string `json:"files"`
	} `json:"skills"`
}

// getSkills returns the summary and the file blocks keyed "skill/path".
func getSkills(t *testing.T, sess *sdk.ClientSession, args map[string]any) (skillsHead, map[string]string) {
	t.Helper()
	head, files, _ := getSkillsSized(t, sess, args)
	return head, files
}

// getSkillsSized also returns the result's total text size.
func getSkillsSized(t *testing.T, sess *sdk.ClientSession, args map[string]any) (skillsHead, map[string]string, int) {
	t.Helper()
	res, err := sess.CallTool(context.Background(), &sdk.CallToolParams{Name: "get_skills", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("get_skills: %s", res.Content[0].(*sdk.TextContent).Text)
	}
	var head skillsHead
	if err := json.Unmarshal([]byte(res.Content[0].(*sdk.TextContent).Text), &head); err != nil {
		t.Fatal(err)
	}
	size := 0
	for _, c := range res.Content {
		size += len(c.(*sdk.TextContent).Text)
	}
	files := map[string]string{}
	for _, c := range res.Content[1:] {
		text := c.(*sdk.TextContent).Text
		hdr, body, _ := strings.Cut(text, "\n")
		key := strings.TrimSuffix(strings.TrimPrefix(hdr, "==> "), " <==")
		files[key] = body
	}
	return head, files, size
}

// planBudget keeps the planning call (states and the procedure) small enough
// for any MCP client to show inline: Claude Code saves a result over 50,000
// characters to a file. A skill's files result may go over that and be saved
// to a file; the agent has read the procedure by then and extracts the files
// from it.
const planBudget = 8 << 10

func TestGetSkills(t *testing.T) {
	old := mcp.Version
	mcp.Version = "v1.2.0"
	t.Cleanup(func() { mcp.Version = old })
	sess := session(t, model.ScopeRead) // read scope is enough
	list, err := skills.List(embedded.FS)
	if err != nil {
		t.Fatal(err)
	}

	// Nothing installed: every skill is new. The planning call carries the
	// states and the procedure, no files, and stays small.
	head, files, size := getSkillsSized(t, sess, map[string]any{})
	fresh := head
	if len(head.Skills) != len(list) || head.How == "" || len(files) != 0 || size > planBudget {
		t.Fatalf("fresh: %d skills (want %d), %d file blocks, %d bytes (budget %d), how %q",
			len(head.Skills), len(list), len(files), size, planBudget, head.How)
	}
	// One skill per call: its files are exactly what `qt skill install`
	// writes, as raw text blocks, with a short how that covers a result the
	// client saved to a file.
	for _, s := range head.Skills {
		if s.State != "new" {
			t.Fatalf("%s: state %s, want new", s.Name, s.State)
		}
		want, err := skills.Render(embedded.FS, s.Name, "v1.2.0")
		if err != nil {
			t.Fatal(err)
		}
		if len(s.Files) != len(want) {
			t.Fatalf("%s: %d files listed, want %d", s.Name, len(s.Files), len(want))
		}
		one, files := getSkills(t, sess, map[string]any{"names": []string{s.Name}})
		if len(one.Skills) != 1 || one.Skills[0].State != "new" || one.How == fresh.How || len(files) != len(want) ||
			!strings.Contains(one.How, "saved this result to a file") {
			t.Fatalf("%s alone: %+v, %d file blocks", s.Name, one, len(files))
		}
		for f, b := range want {
			if files[s.Name+"/"+f] != string(b) {
				t.Fatalf("%s/%s differs from Render:\n%q\nwant\n%q", s.Name, f, files[s.Name+"/"+f], b)
			}
		}
	}
	// Two skills is a planning call too: no files.
	if head, files := getSkills(t, sess, map[string]any{"names": []string{"qt-qa", "qt-pair"}}); len(head.Skills) != 2 || head.How != fresh.How || len(files) != 0 {
		t.Fatalf("two names: %+v, %d file blocks", head, len(files))
	}

	// Current hash: nothing to do, and the no-op how says so — {} left an
	// agent that had run the install-skills prompt with no guidance.
	h, _ := skills.Hash(embedded.FS, "quick-ticket")
	head, files = getSkills(t, sess, map[string]any{"names": []string{"quick-ticket"},
		"installed": []map[string]any{{"name": "quick-ticket", "hash": h}}})
	if len(head.Skills) != 0 || head.How == "" || !strings.Contains(head.How, "still new in another") || len(files) != 0 {
		t.Fatalf("current: %+v", head)
	}
	raw, err := sess.CallTool(context.Background(), &sdk.CallToolParams{Name: "get_skills", Arguments: map[string]any{
		"names": []string{"quick-ticket"}, "installed": []map[string]any{{"name": "quick-ticket", "hash": h}}}})
	if err != nil || !strings.Contains(raw.Content[0].(*sdk.TextContent).Text, "Nothing to do") {
		t.Fatalf("nothing to do must carry the no-op how, got %v %v", raw, err)
	}

	// Old hash and no files: outdated, asking for the files.
	head, files = getSkills(t, sess, map[string]any{"names": []string{"quick-ticket"},
		"installed": []map[string]any{{"name": "quick-ticket", "hash": "sha256:old"}}})
	if len(head.Skills) != 1 || head.Skills[0].State != "outdated" || len(files) != 0 {
		t.Fatalf("outdated: %+v", head)
	}

	// An older, unedited install (stamped from different upstream content):
	// update. The same install with a team edit: merge.
	md, _ := embedded.FS.ReadFile("quick-ticket/SKILL.md")
	older := fstest.MapFS{"quick-ticket/SKILL.md": {Data: []byte(strings.Replace(string(md), "# Working with quick-ticket", "# Working with qt", 1))}}
	prev, err := skills.Render(older, "quick-ticket", "v1.1.0")
	if err != nil {
		t.Fatal(err)
	}
	send := func(content string) skillsHead {
		head, _ := getSkills(t, sess, map[string]any{"names": []string{"quick-ticket"},
			"installed": []map[string]any{{"name": "quick-ticket", "files": map[string]string{"SKILL.md": content}}}})
		return head
	}
	if head := send(string(prev["SKILL.md"])); len(head.Skills) != 1 || head.Skills[0].State != "update" {
		t.Fatalf("unedited older install: %+v", head)
	}
	edited := strings.Replace(string(prev["SKILL.md"]), "## Labels (customise here)", "## Labels (customise here)\n\nTeam: area:billing is ours.", 1)
	head = send(edited)
	if len(head.Skills) != 1 || head.Skills[0].State != "merge" {
		t.Fatalf("edited older install: %+v", head)
	}

	// Merging the team edit into the returned files keeps their stamp: the
	// result reads as modified but current, and get_skills leaves it alone.
	_, files = getSkills(t, sess, map[string]any{"names": []string{"quick-ticket"},
		"installed": []map[string]any{{"name": "quick-ticket", "files": map[string]string{"SKILL.md": edited}}}})
	merged := strings.Replace(files["quick-ticket/SKILL.md"], "## Labels (customise here)", "## Labels (customise here)\n\nTeam: area:billing is ours.", 1)
	st, err := skills.Check(embedded.FS, "quick-ticket", "v1.2.0", map[string][]byte{"SKILL.md": []byte(merged)})
	if err != nil || !st.Modified || st.Outdated {
		t.Fatalf("merged result: %s %+v (%v)", st, st, err)
	}
	if head := send(merged); len(head.Skills) != 0 || head.How == "" {
		t.Fatalf("merged install should need nothing: %+v", head)
	}

	// The procedure quotes its block header literally, not HTML-escaped,
	// says to fetch files one skill at a time, and points at qt skill install
	// with the server's version to compare.
	if !strings.Contains(fresh.How, `"==> <skill>/<path> <=="`) {
		t.Fatalf("how is escaped: %q", fresh.How)
	}
	for _, want := range []string{"names = [that skill]", "qt skill install", "--user", "--dir", "v1.2.0",
		"which harness(s)", ".opencode/skills", "~/.config/opencode/skills",
		"still new in another", "wherever its docs say"} {
		if !strings.Contains(fresh.How, want) {
			t.Fatalf("how lacks %q: %q", want, fresh.How)
		}
	}
	// The install interview drafts the worktree setup rule, assuming no
	// script name.
	if !strings.Contains(fresh.How, "worktree setup command") || strings.Contains(fresh.How, "setup-worktree") {
		t.Fatalf("how lacks the worktree setup step: %q", fresh.How)
	}

	// No SKILL.md but a differing local file where upstream writes one: never
	// "new" (write over it), always "merge", as the CLI refuses too.
	headC, _ := getSkills(t, sess, map[string]any{"names": []string{"qt-commander"},
		"installed": []map[string]any{{"name": "qt-commander", "files": map[string]string{"backends/herdr.md": "ours\n"}}}})
	if len(headC.Skills) != 1 || headC.Skills[0].State != "merge" {
		t.Fatalf("conflicting local file: %+v", headC)
	}

	// File keys must be relative to the skill's directory. A prefixed key is
	// refused rather than misread as "not installed" (which says overwrite).
	res, err := sess.CallTool(context.Background(), &sdk.CallToolParams{Name: "get_skills", Arguments: map[string]any{
		"names": []string{"quick-ticket"}, "installed": []map[string]any{{"name": "quick-ticket",
			"files": map[string]string{"./SKILL.md": "x"}}}}})
	if err != nil || !res.IsError || !strings.Contains(res.Content[0].(*sdk.TextContent).Text, "relative to the skill") {
		t.Fatalf("./SKILL.md key: %+v %v", res, err)
	}
	// Files sent but no SKILL.md among them (e.g. a wrong prefix that still
	// passes as a path): merge, never new.
	if head := sendFilesForQuickTicket(t, sess, map[string]string{".claude/skills/quick-ticket/SKILL.md": "x"}); len(head.Skills) != 1 || head.Skills[0].State != "merge" {
		t.Fatalf("files without SKILL.md: %+v", head)
	}

	// An unstamped (hand-written) SKILL.md is merged, not overwritten.
	if head := send("---\nname: quick-ticket\ndescription: ours\n---\n# Ours\n"); len(head.Skills) != 1 || head.Skills[0].State != "merge" {
		t.Fatalf("unmanaged install: %+v", head)
	}

	// Newer wins over a conflict, as in the CLI: never merge older files over it.
	nc, _ := skills.Render(embedded.FS, "qt-commander", "v9.0.0")
	headN, _ := getSkills(t, sess, map[string]any{"names": []string{"qt-commander"},
		"installed": []map[string]any{{"name": "qt-commander", "files": map[string]string{
			"SKILL.md": string(nc["SKILL.md"]), "backends/herdr.md": "ours\n"}}}})
	if len(headN.Skills) != 1 || headN.Skills[0].State != "newer" {
		t.Fatalf("newer with a conflicting file: %+v", headN)
	}

	// Installed by a newer quick-ticket: left alone.
	newer, _ := skills.Render(older, "quick-ticket", "v9.0.0")
	if head := send(string(newer["SKILL.md"])); len(head.Skills) != 1 || head.Skills[0].State != "newer" {
		t.Fatalf("newer: %+v", head)
	}

	// Repeated names return the skill once, so output can't be amplified.
	headD, filesD := getSkills(t, sess, map[string]any{"names": []string{"qt-qa", "qt-qa", "qt-qa"}})
	if len(headD.Skills) != 1 || len(filesD) != len(headD.Skills[0].Files) {
		t.Fatalf("duplicate names: %d skills, %d files", len(headD.Skills), len(filesD))
	}

	// Input limits: many names stay cheap (unknown ones fail at once), and
	// too many files or too many bytes are refused.
	many := make([]string, 100000)
	for i := range many {
		many[i] = fmt.Sprintf("skill-%d", i)
	}
	start := time.Now()
	resL, err := sess.CallTool(context.Background(), &sdk.CallToolParams{Name: "get_skills", Arguments: map[string]any{"names": many}})
	if err != nil || !resL.IsError || time.Since(start) > 2*time.Second {
		t.Fatalf("100k names: err %v, isError %v, took %s", err, resL != nil && resL.IsError, time.Since(start))
	}
	tooMany := map[string]string{}
	for i := 0; i < 65; i++ {
		tooMany[fmt.Sprintf("f%d.md", i)] = "x"
	}
	for label, files := range map[string]map[string]string{
		"65 files":   tooMany,
		"over 1 MiB": {"SKILL.md": strings.Repeat("x", 1<<20+1)},
	} {
		resL, err := sess.CallTool(context.Background(), &sdk.CallToolParams{Name: "get_skills", Arguments: map[string]any{
			"names": []string{"quick-ticket"}, "installed": []map[string]any{{"name": "quick-ticket", "files": files}}}})
		if err != nil || !resL.IsError {
			t.Fatalf("%s accepted: %v", label, err)
		}
	}

	// Unknown skill names are an error that lists the real ones.
	res, err = sess.CallTool(context.Background(), &sdk.CallToolParams{Name: "get_skills", Arguments: map[string]any{"names": []string{"nope"}}})
	if err != nil || !res.IsError || !strings.Contains(res.Content[0].(*sdk.TextContent).Text, "quick-ticket") {
		t.Fatalf("unknown name: %+v %v", res, err)
	}
}

func TestInstallSkillsPrompt(t *testing.T) {
	sess := session(t, model.ScopeRead)
	ctx := context.Background()
	list, err := sess.ListPrompts(ctx, nil)
	if err != nil || len(list.Prompts) != 1 || list.Prompts[0].Name != "install-skills" {
		t.Fatalf("prompts: %+v %v", list, err)
	}
	for scope, want := range map[string]string{"": "ask me whether", "repo": "Install them in this repo", "global": "Install them globally"} {
		args := map[string]string{}
		if scope != "" {
			args["scope"] = scope
		}
		p, err := sess.GetPrompt(ctx, &sdk.GetPromptParams{Name: "install-skills", Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		text := p.Messages[0].Content.(*sdk.TextContent).Text
		if !strings.Contains(text, want) || !strings.Contains(text, "get_skills") {
			t.Fatalf("scope %q: %s", scope, text)
		}
	}
	// The prompt speaks in harnesses (Claude Code, OpenCode, etc.), with
	// the directories as parenthetical facts.
	p, err := sess.GetPrompt(ctx, &sdk.GetPromptParams{Name: "install-skills", Arguments: map[string]string{"scope": "repo"}})
	if err != nil {
		t.Fatal(err)
	}
	if text := p.Messages[0].Content.(*sdk.TextContent).Text; !strings.Contains(text, "harness") || !strings.Contains(text, ".opencode/skills") {
		t.Fatalf("repo scope lacks the harness framing: %s", text)
	}
	if _, err := sess.GetPrompt(ctx, &sdk.GetPromptParams{Name: "install-skills", Arguments: map[string]string{"scope": "team"}}); err == nil {
		t.Fatal("bad scope accepted")
	}
}

func sendFilesForQuickTicket(t *testing.T, sess *sdk.ClientSession, files map[string]string) skillsHead {
	t.Helper()
	head, _ := getSkills(t, sess, map[string]any{"names": []string{"quick-ticket"},
		"installed": []map[string]any{{"name": "quick-ticket", "files": files}}})
	return head
}
