package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cutie-hq/cutie/internal/client"
	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/mcpsetup/mcpsetuptest"
)

// The fake-client harness is mcpsetuptest's, shared with internal/mcpsetup's
// tests.
var (
	writeFile = mcpsetuptest.WriteFile
	readLog   = mcpsetuptest.ReadLog
	sameCalls = mcpsetuptest.SameCalls
)

const pastedEntry = mcpsetuptest.PastedEntry

// setupEnv sandboxes the clients' configs with fake clients on PATH (see
// mcpsetuptest.Sandbox) and works in a new repo with no board. The CUTIE_URL
// and CUTIE_TOKEN pair counts as signed in; tests that sign in clear it.
func setupEnv(t *testing.T) (home, repo, log string) {
	t.Helper()
	localEnv(t)
	home, log = mcpsetuptest.Sandbox(t)
	t.Setenv("CUTIE_URL", "http://qt.invalid")
	t.Setenv("CUTIE_TOKEN", "cutie_envenvenvenv")
	repo = newRepo(t, "")
	t.Chdir(repo)
	return home, repo, log
}

// claudeWant is the entry qt mcp setup gives Claude Code for args.
func claudeWant(args ...string) string {
	b, _ := json.Marshal(map[string]any{"type": "stdio", "command": qtCommand(), "args": append([]string{"mcp"}, args...)})
	return string(b)
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// --dry-run shows the change but runs no client, writes nothing and signs
// nobody in; the old entry's server is the one it would sign in to.
func TestMCPSetupDryRun(t *testing.T) {
	home, repo, log := setupEnv(t)
	t.Setenv("CUTIE_URL", "")
	t.Setenv("CUTIE_TOKEN", "")
	cfg := filepath.Join(home, ".claude", ".claude.json")
	body := `{"mcpServers":{"cutie":` + pastedEntry + `}}`
	writeFile(t, cfg, body)

	out, _, err := run(newRoot(), "", "mcp", "setup", "claude", "opencode", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"Would sign in to https://cutie.example\n", "): would have replaced cutie", "OpenCode (user, " + filepath.Join(home, ".config", "opencode", "opencode.json") + "): would have added cutie"} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
	// The user's global config is never edited, so a user-scope dry run
	// has no flag line at all (T-141 revision).
	if strings.Contains(out, "mcp_skills") {
		t.Errorf("user-scope dry run mentions the skills flag:\n%s", out)
	}
	if calls := readLog(t, log); calls != "" {
		t.Errorf("clients ran:\n%s", calls)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "opencode", "opencode.json")); !os.IsNotExist(err) {
		t.Errorf("dry run wrote the OpenCode config: %v", err)
	}
	if b, _ := os.ReadFile(cfg); string(b) != body {
		t.Errorf("config changed: %s", b)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "cutie", "config.json")); !os.IsNotExist(err) {
		t.Errorf("a login was saved: %v", err)
	}

	// At project scope the repo's opencode.json would get the flag.
	out, _, err = run(newRoot(), "", "mcp", "setup", "--scope", "project", "opencode", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"OpenCode (project, " + filepath.Join(repo, "opencode.json") + "): would have added cutie", "would set experimental.mcp_skills: true (loads the board's skills)"} {
		if !strings.Contains(out, s) {
			t.Errorf("project dry-run output lacks %q:\n%s", s, out)
		}
	}
	if calls := readLog(t, log); calls != "" {
		t.Errorf("clients ran:\n%s", calls)
	}
	if _, err := os.Stat(filepath.Join(repo, "opencode.json")); !os.IsNotExist(err) {
		t.Errorf("dry run wrote the repo's opencode.json: %v", err)
	}
}

// --scope project writes this repo's entries at its top level, with --as and
// --env, through each client's CLI run there; an unrelated entry stays.
func TestMCPSetupProject(t *testing.T) {
	_, repo, log := setupEnv(t)
	writeFile(t, filepath.Join(repo, ".mcp.json"), `{"mcpServers":{"other":{"type":"stdio","command":"x"}}}`)
	sub := filepath.Join(repo, "sub")
	os.Mkdir(sub, 0o755)
	t.Chdir(sub)

	out, _, err := run(newRoot(), "", "mcp", "setup", "--scope", "project", "--as", "w1", "-e", "K=V", "claude", "opencode")
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	entry := mustJSON(map[string]any{"type": "stdio", "command": qtCommand(), "args": []string{"mcp", "--as", "w1"}, "env": map[string]string{"K": "V"}})
	want := "claude [" + repo + "] mcp add-json --scope project cutie\n" +
		"json " + entry + "\n" +
		"opencode [" + repo + "] mcp add cutie --env K=V -- " + qtCommand() + " mcp --as w1\n"
	if got := readLog(t, log); !sameCalls(got, want) {
		t.Fatalf("calls:\n%s\nwant:\n%s", got, want)
	}
	for _, s := range []string{"Claude Code (project, " + filepath.Join(repo, ".mcp.json") + "): added cutie", "approve cutie when the next session starts", "OpenCode (project, " + filepath.Join(repo, "opencode.json") + "): added cutie", "set experimental.mcp_skills: true (loads the board's skills)"} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
	if strings.Contains(out, `"other"`) {
		t.Errorf("output names the other entry:\n%s", out)
	}
	// The skills flag lands in the same opencode.json the entry goes to
	// (the fake client writes no file, so setup's edit is all of it).
	if b, err := os.ReadFile(filepath.Join(repo, "opencode.json")); err != nil || string(b) != "{\n  \"experimental\": {\n    \"mcp_skills\": true\n  }\n}\n" {
		t.Errorf("repo opencode.json lacks the skills flag:\n%s", b)
	}

	// A -e key must be a variable name, never something opencode would
	// read as a flag (--env -h=1 prints its help and exits 0).
	os.Remove(log)
	if _, _, err := run(newRoot(), "", "mcp", "setup", "--scope", "project", "-e", "-h=1", "opencode"); err == nil || !strings.Contains(err.Error(), `--env "-h=1": want KEY=VALUE`) || readLog(t, log) != "" {
		t.Fatalf("a flag-like -e key: %v %q", err, readLog(t, log))
	}
}

// A repo with a local board gets this repo's entry, with no sign-in:
// Claude Code's local scope (filed under the main checkout, so worktrees
// share it, and read from there to show the change) and OpenCode's project
// file, and Codex's .codex/config.toml, with notes on worktrees. With no
// client named, every supported one on PATH is set up.
func TestMCPSetupLocalBoard(t *testing.T) {
	home, repo, log := setupEnv(t)
	t.Setenv("CUTIE_URL", "")
	t.Setenv("CUTIE_TOKEN", "")
	writeFile(t, boardDB(repo), "")
	key, _ := filepath.EvalSymlinks(repo)
	cfg := filepath.Join(home, ".claude", ".claude.json")
	writeFile(t, cfg, `{"projects":{`+mustJSON(key)+`:{"mcpServers":{"cutie":`+pastedEntry+`}}}}`)

	out, _, err := run(newRoot(), "", "mcp", "setup")
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	want := "claude [" + repo + "] mcp remove --scope local cutie\n" +
		"claude [" + repo + "] mcp add-json --scope local cutie\n" +
		"json " + claudeWant() + "\n" +
		"opencode [" + repo + "] mcp add cutie -- " + qtCommand() + " mcp\n" +
		"codex [" + repo + "] {" + filepath.Join(repo, ".codex") + "} mcp add cutie -- " + qtCommand() + " mcp\n"
	if got := readLog(t, log); !sameCalls(got, want) {
		t.Fatalf("calls:\n%s\nwant:\n%s", got, want)
	}
	for _, s := range []string{"Local board " + boardDB(repo) + ": no sign-in needed\n", "Claude Code (local, " + cfg + "): replaced cutie", "the local entry wins in this repo", "OpenCode (project, " + filepath.Join(repo, "opencode.json") + "): added cutie", "new worktrees get it once it's committed", "Codex (project, " + filepath.Join(repo, ".codex", "config.toml") + "): added cutie"} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}

	// From a linked worktree: the Claude entry is the one filed under the
	// main checkout, and OpenCode's is the worktree's committed
	// opencode.jsonc, so no note about committing it.
	writeFile(t, filepath.Join(repo, "opencode.jsonc"), "{}\n")
	git(t, repo, "add", "opencode.jsonc")
	git(t, repo, "commit", "-q", "-m", "opencode")
	wt := filepath.Join(filepath.Dir(repo), "wt")
	git(t, repo, "worktree", "add", "-q", wt)
	t.Chdir(wt)
	os.Remove(log)
	out, _, err = run(newRoot(), "", "mcp", "setup")
	if err != nil {
		t.Fatalf("setup in a worktree: %v\n%s", err, out)
	}
	want = "claude [" + wt + "] mcp remove --scope local cutie\n" +
		"claude [" + wt + "] mcp add-json --scope local cutie\n" +
		"json " + claudeWant() + "\n" +
		"opencode [" + wt + "] mcp add cutie -- " + qtCommand() + " mcp\n" +
		"codex [" + wt + "] {" + filepath.Join(wt, ".codex") + "} mcp add cutie -- " + qtCommand() + " mcp\n"
	if got := readLog(t, log); !sameCalls(got, want) {
		t.Fatalf("calls in a worktree:\n%s\nwant:\n%s", got, want)
	}
	if !strings.Contains(out, "OpenCode (project, "+filepath.Join(wt, "opencode.jsonc")+"): added cutie") || strings.Contains(out, "this one is opencode") {
		t.Errorf("worktree output:\n%s", out)
	}
	if b, _ := os.ReadFile(filepath.Join(wt, "opencode.jsonc")); string(b) != "{\"experimental\": {\"mcp_skills\": true}}\n" {
		t.Errorf("worktree opencode.jsonc lacks the skills flag:\n%s", b)
	}
	t.Chdir(repo)

	// --scope user still writes the user entry; --as and --env don't go in it.
	os.Remove(log)
	if _, _, err := run(newRoot(), "", "mcp", "setup", "claude", "--scope", "user"); err != nil || !strings.Contains(readLog(t, log), "add-json --scope user cutie") {
		t.Fatalf("--scope user: %v %q", err, readLog(t, log))
	}
	if _, _, err := run(newRoot(), "", "mcp", "setup", "--scope", "user", "--as", "w1"); err == nil || !strings.Contains(err.Error(), "--as and --env go in a repo's entry") {
		t.Fatalf("--as in the user entry: %v", err)
	}
}

// With no working login, setup runs qt auth login first, and writes nothing
// if that fails: a rejected saved login signs in again at its server.
func TestMCPSetupLoginFails(t *testing.T) {
	srvURL, _ := hostedEnv(t)
	home, _, log := setupEnv(t)
	t.Setenv("CUTIE_URL", "")
	t.Setenv("CUTIE_TOKEN", "")

	if _, _, err := run(newRoot(), "", "mcp", "setup", "claude", "--url", srvURL); err == nil || !strings.Contains(err.Error(), "pass --token-stdin") || !strings.Contains(err.Error(), "sign in with qt auth login, then run qt mcp setup again") {
		t.Fatalf("no login, no OIDC, no terminal: %v", err)
	}
	writeFile(t, filepath.Join(home, ".config", "cutie", "config.json"), `{"url":"`+srvURL+`","token":"cutie_revokedrevokedrevoked"}`)
	_, stderr, err := run(newRoot(), "", "mcp", "setup", "claude")
	if err == nil || !strings.Contains(err.Error(), "pass --token-stdin") || !strings.Contains(stderr, "The saved login for "+srvURL+" no longer works") {
		t.Fatalf("rejected login: %v %q", err, stderr)
	}
	if calls := readLog(t, log); calls != "" {
		t.Errorf("clients ran:\n%s", calls)
	}
}

// On a fresh machine setup takes one device approval, saves the login, and
// then registers the server; a URL pasted from the browser, with its path,
// names the server (T-125), and the entry reaches it.
func TestMCPSetupDeviceLogin(t *testing.T) {
	var sess string
	srvURL, tok := hostedEnv(t, withOIDC, rootSSO(t, &sess))
	_, repo, log := setupEnv(t)
	t.Setenv("CUTIE_URL", "")
	t.Setenv("CUTIE_TOKEN", "")
	defer func(d time.Duration) { control.DevicePollInterval = d }(control.DevicePollInterval)
	control.DevicePollInterval = time.Second
	opened := ""
	defer func(f func(string) error) { openBrowser = f }(openBrowser)
	openBrowser = func(u string) error { opened = u; return nil }

	cmd := newRoot()
	var stdout bytes.Buffer
	var stderr syncBuffer
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"mcp", "setup", "claude", "--url", srvURL + "/board"})
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	done := make(chan error, 1)
	go func() { done <- cmd.Execute() }()
	approveDevice(t, srvURL, sess, &stderr, &opened)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("setup: %v\n%s", err, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("setup still waiting: %s", stderr.String())
	}
	if g, err := loadGlobal(); err != nil || g.login() == nil || g.login().URL != srvURL {
		t.Fatalf("saved login: %v", err)
	}
	if out := stdout.String(); !strings.HasPrefix(out, "Logged in to "+srvURL) || !strings.Contains(out, "added cutie") {
		t.Errorf("output: %s", out)
	}
	if calls := readLog(t, log); !sameCalls(calls, "claude ["+repo+"] mcp add-json --scope user cutie\njson "+claudeWant()+"\n") {
		t.Errorf("calls:\n%s", readLog(t, log))
	}
	e := &matrixEnv{t: t, repo: repo, srvURL: srvURL, tok: tok}
	if id, _ := createVia(t, t.TempDir(), claudeEntry(t, log, "user"), "device", "T"); !e.onServer(id, "device") {
		t.Errorf("%s isn't on the server", id)
	}
}

// matrixEnv is one TestMCPSetupMatrix row's world: fake clients in a
// sandbox, a repo with no board (repo) and a real server.
type matrixEnv struct {
	t                    *testing.T
	home, repo, log, dir string // dir: where setup runs (default repo)
	srvURL, tok          string
}

// signIn saves a working login to the row's server.
func (e *matrixEnv) signIn() {
	e.t.Helper()
	if out, _, err := run(newRoot(), e.tok, "auth", "login", "--url", e.srvURL, "--token-stdin"); err != nil {
		e.t.Fatalf("login: %v\n%s", err, out)
	}
}

// initBoard runs qt init in the row's repo.
func (e *matrixEnv) initBoard() {
	e.t.Helper()
	qtIn(e.t, e.repo, nil, "", "init", "--yes").ok(e.t, "init")
	db := boardDB(e.repo)
	e.t.Cleanup(func() { stopDaemon(db) })
}

// setup runs qt mcp setup in dir and fails the test if it fails.
func (e *matrixEnv) setup(dir string, args ...string) string {
	e.t.Helper()
	e.t.Chdir(dir)
	out, stderr, err := run(newRoot(), "", append([]string{"mcp", "setup"}, args...)...)
	if err != nil {
		e.t.Fatalf("setup %v in %s: %v\n%s%s", args, dir, err, out, stderr)
	}
	return out
}

// claudeEntry is the args of the last Claude Code entry setup added at
// scope, whose command must be this qt.
func claudeEntry(t *testing.T, log, scope string) []string {
	t.Helper()
	calls := readLog(t, log)
	lines := strings.Split(calls, "\n")
	for i := len(lines) - 1; i > 0; i-- {
		if !strings.HasPrefix(lines[i], "json ") || !strings.HasSuffix(lines[i-1], " mcp add-json --scope "+scope+" cutie") {
			continue
		}
		var e struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		}
		if err := json.Unmarshal([]byte(lines[i][5:]), &e); err != nil || e.Command != qtCommand() {
			t.Fatalf("the %s entry runs %q, not this qt (%v): %s", scope, e.Command, err, lines[i])
		}
		return e.Args
	}
	t.Fatalf("no %s entry added:\n%s", scope, calls)
	return nil
}

// createVia starts an entry's command (args) in dir, as its client would,
// and creates a ticket through it: the new id and the initialize reply.
// project "" leaves the project to the session's default.
func createVia(t *testing.T, dir string, args []string, title, project string) (id, init string) {
	t.Helper()
	p, _ := startQT(t, dir, nil, args...)
	init = p.open()
	in := map[string]any{"title": title}
	if project != "" {
		in["project"] = project
	}
	p.send(rpcCall(2, "create_ticket", in))
	_, text := p.recv()
	var out struct {
		ID string `json:"id"`
	}
	if json.Unmarshal([]byte(text), &out); out.ID == "" {
		t.Fatalf("create_ticket from %s: %s", dir, text)
	}
	return out.ID, init
}

// onServer reports whether the row's server has ticket id titled title.
func (e *matrixEnv) onServer(id, title string) bool {
	var tk struct {
		Title string `json:"title"`
	}
	err := client.New(e.srvURL, e.tok).Do(context.Background(), "GET", "/v1/tickets/"+id, nil, &tk)
	return err == nil && tk.Title == title
}

// onLocal reports whether the repo's local board has ticket id titled title.
func (e *matrixEnv) onLocal(id, title string) bool {
	r := qtIn(e.t, e.repo, nil, "", "get", id, "-f", "id,title")
	return r.code == 0 && strings.Contains(r.out, title)
}

// launchCheck runs one registered entry and checks where its ticket lands.
type launchCheck struct {
	scope   string                    // the entry: user or local
	dir     func(e *matrixEnv) string // where its client starts it
	board   string                    // server or local
	project string                    // the prefix the new ticket gets
	send    string                    // project create_ticket names ("": the session default)
}

// The chain qt mcp setup exists for, per board combination: setup writes an
// entry, the client starts its command from some directory, and a tool call
// lands on the expected board and project. Plus setup's cheap edge cases.
// The fake clients write no config (Part B of T-126 runs the real ones:
// TestRealClients).
func TestMCPSetupMatrix(t *testing.T) {
	elsewhere := func(e *matrixEnv) string { return e.t.TempDir() }
	inRepo := func(e *matrixEnv) string { return e.repo }
	rows := []struct {
		name        string
		prep        func(e *matrixEnv)
		args        []string
		out, notOut []string
		stderr, err string
		noCalls     bool
		launch      []launchCheck
	}{{
		// A working saved login skips sign-in, and the user entry reaches
		// the server from any directory.
		name:   "hosted login",
		prep:   (*matrixEnv).signIn,
		args:   []string{"claude"},
		out:    []string{"Signed in to {srv} as root\n", "Claude Code (user, "},
		notOut: []string{"Logged in"},
		launch: []launchCheck{{scope: "user", dir: elsewhere, board: "server", project: "T", send: "T"}},
	}, {
		// The user entry, set up first from outside the repo, still serves
		// other directories; in the repo, its local entry reaches the daemon.
		name: "hosted login and a local board",
		prep: func(e *matrixEnv) {
			e.signIn()
			e.initBoard()
			e.setup(e.t.TempDir(), "claude")
		},
		args: []string{"claude"},
		out:  []string{"Local board " + "{db}" + ": no sign-in needed\n", "Claude Code (local, "},
		launch: []launchCheck{
			{scope: "local", dir: inRepo, board: "local", project: "T"},
			{scope: "user", dir: elsewhere, board: "server", project: "T", send: "T"},
		},
	}, {
		// A repo mapped to a project sends it (X-Cutie-Project), and creates
		// default to it.
		name: "repo mapped to a project",
		prep: func(e *matrixEnv) {
			git(e.t, e.repo, "remote", "add", "origin", "git@git.example.com:team/app.git")
			e.signIn()
			qtIn(e.t, e.repo, nil, "", "config", "set", "project", "ops").ok(e.t, "set project")
		},
		args:   []string{"claude"},
		launch: []launchCheck{{scope: "user", dir: inRepo, board: "server", project: "OPS"}},
	}, {
		name: "mapped repo from a linked worktree",
		prep: func(e *matrixEnv) {
			git(e.t, e.repo, "remote", "add", "origin", "git@git.example.com:team/app.git")
			e.signIn()
			qtIn(e.t, e.repo, nil, "", "config", "set", "project", "ops").ok(e.t, "set project")
			wt := filepath.Join(filepath.Dir(e.repo), "wt")
			git(e.t, e.repo, "worktree", "add", "-q", wt)
			e.dir = wt
		},
		args:   []string{"claude"},
		launch: []launchCheck{{scope: "user", dir: func(e *matrixEnv) string { return e.dir }, board: "server", project: "OPS"}},
	}, {
		// CUTIE_URL and CUTIE_TOKEN are a board: no sign-in, nothing saved, and
		// the entry (started with them) reaches that server.
		name: "hosted board from CUTIE_URL and CUTIE_TOKEN",
		prep: func(e *matrixEnv) {
			e.t.Setenv("CUTIE_URL", e.srvURL)
			e.t.Setenv("CUTIE_TOKEN", e.tok)
		},
		args:   []string{"claude"},
		notOut: []string{"Signed in", "Logged in"},
		launch: []launchCheck{{scope: "user", dir: elsewhere, board: "server", project: "T", send: "T"}},
	}, {
		// A saved login whose server doesn't answer: set up anyway.
		name: "unreachable server",
		prep: func(e *matrixEnv) {
			writeFile(e.t, filepath.Join(e.home, ".config", "cutie", "config.json"), `{"url":"http://`+freeAddr(e.t)+`","token":"cutie_unreachableunreachable"}`)
		},
		args:   []string{"claude"},
		stderr: "; setting up anyway\n",
		out:    []string{"Claude Code (user, "},
	}, {
		// Run again over the entry Claude Code now holds: nothing to do.
		name: "claude twice",
		prep: func(e *matrixEnv) {
			e.signIn()
			e.setup(e.repo, "claude")
			entry := readLog(e.t, e.log)
			entry = entry[strings.Index(entry, "\njson ")+6:]
			writeFile(e.t, filepath.Join(e.home, ".claude", ".claude.json"), `{"mcpServers":{"cutie":`+strings.TrimSpace(entry)+`}}`)
			os.Remove(e.log)
		},
		args:    []string{"claude"},
		out:     []string{"Claude Code (user, " + "{home}" + "/.claude/.claude.json): cutie is already set up\n"},
		noCalls: true,
	}, {
		name: "no client on PATH",
		prep: func(e *matrixEnv) {
			g, err := exec.LookPath("git")
			if err != nil {
				e.t.Fatal(err)
			}
			bin := e.t.TempDir()
			if err := os.Symlink(g, filepath.Join(bin, "git")); err != nil {
				e.t.Fatal(err)
			}
			e.t.Setenv("PATH", bin)
		},
		err:     "no supported MCP client on PATH (claude, opencode, codex)",
		noCalls: true,
	}, {
		name:    "unknown client",
		args:    []string{"cursor"},
		err:     `unknown client "cursor": want claude or opencode or codex`,
		noCalls: true,
	}, {
		// A repo's entry with no board in the repo serves the login's board.
		name:   "local scope, no board, signed in",
		prep:   (*matrixEnv).signIn,
		args:   []string{"--scope", "local", "claude"},
		out:    []string{"Signed in to {srv} as root\n", "Claude Code (local, "},
		launch: []launchCheck{{scope: "local", dir: inRepo, board: "server", project: "T", send: "T"}},
	}}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			srvURL, tok := hostedEnv(t)
			home, repo, log := setupEnv(t)
			t.Setenv("CUTIE_URL", "")
			t.Setenv("CUTIE_TOKEN", "")
			e := &matrixEnv{t: t, home: home, repo: repo, log: log, dir: repo, srvURL: srvURL, tok: tok}
			if row.prep != nil {
				row.prep(e)
			}
			expand := strings.NewReplacer("{srv}", srvURL, "{db}", boardDB(repo), "{home}", home).Replace
			t.Chdir(e.dir)
			out, stderr, err := run(newRoot(), "", append([]string{"mcp", "setup"}, row.args...)...)
			switch {
			case row.err != "":
				if err == nil || err.Error() != row.err {
					t.Fatalf("setup: %v, want error %q\n%s", err, row.err, out)
				}
			case err != nil:
				t.Fatalf("setup: %v\n%s%s", err, out, stderr)
			}
			for _, s := range row.out {
				if !strings.Contains(out, expand(s)) {
					t.Errorf("output lacks %q:\n%s", expand(s), out)
				}
			}
			for _, s := range row.notOut {
				if strings.Contains(out, s) {
					t.Errorf("output has %q:\n%s", s, out)
				}
			}
			if !strings.Contains(stderr, row.stderr) {
				t.Errorf("stderr lacks %q: %s", row.stderr, stderr)
			}
			if calls := readLog(t, log); row.noCalls != (calls == "") {
				t.Errorf("client calls (want none: %v):\n%s", row.noCalls, calls)
			}
			for i, l := range row.launch {
				dir := l.dir(e)
				title := fmt.Sprintf("%s %d", row.name, i)
				id, init := createVia(t, dir, claudeEntry(t, log, l.scope), title, l.send)
				if !strings.HasPrefix(id, l.project+"-") {
					t.Errorf("%s entry from %s created %s, want project %s", l.scope, dir, id, l.project)
				}
				if l.send == "" && l.project != "T" && !strings.Contains(init, "Default project (set by this client): "+l.project+".") {
					t.Errorf("%s entry from %s: no default project %s in %s", l.scope, dir, l.project, init)
				}
				onServer, onLocal := e.onServer(id, title), l.board == "local" && e.onLocal(id, title)
				if (l.board == "server") != onServer || (l.board == "local") != onLocal {
					t.Errorf("%s entry from %s: %s on the server %v, on the local board %v; want the %s board", l.scope, dir, id, onServer, onLocal, l.board)
				}
			}
		})
	}
}
