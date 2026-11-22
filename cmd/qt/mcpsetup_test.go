package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/client"
	"github.com/brendanstennett/quick-ticket/internal/control"
)

// fakeClient stands in for claude and opencode: it logs each call (its
// name, working directory and args, with add-json's JSON on a line of its
// own) and fails the first $FAKE_FAIL_ADDS add-json calls. Like Claude Code
// inside a session, it refuses add-json's JSON on stdin.
const fakeClient = `#!/bin/sh
if [ "$2" != "add-json" ]; then
  printf '%s [%s] %s\n' "$(basename "$0")" "$PWD" "$*" >> "$FAKE_LOG"
  exit 0
fi
printf '%s [%s] %s %s %s %s %s\njson %s\n' "$(basename "$0")" "$PWD" "$1" "$2" "$3" "$4" "$5" "$6" >> "$FAKE_LOG"
if [ "$6" = "-" ]; then echo "Reading the JSON from stdin is refused inside a Claude Code session" >&2; exit 1; fi
n=$(cat "$FAKE_LOG.adds" 2>/dev/null || echo 0); n=$((n+1)); echo $n > "$FAKE_LOG.adds"
if [ -n "$FAKE_FAIL_ADDS" ] && [ "$n" -le "$FAKE_FAIL_ADDS" ]; then echo "add failed for qt_failfailfailfail9999" >&2; exit 1; fi
`

const pastedToken = "qt_pastedpastedpasted1234"

// setupEnv sandboxes HOME and every client config dir, puts the fake
// clients first on PATH, and works in a new repo with no board. The QT_URL
// and QT_TOKEN pair counts as signed in; tests that sign in clear it.
func setupEnv(t *testing.T) (home, repo, log string) {
	t.Helper()
	localEnv(t)
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	bin := t.TempDir()
	for _, n := range []string{"claude", "opencode"} {
		if err := os.WriteFile(filepath.Join(bin, n), []byte(fakeClient), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	log = filepath.Join(t.TempDir(), "log")
	t.Setenv("FAKE_LOG", log)
	t.Setenv("FAKE_FAIL_ADDS", "")
	t.Setenv("QT_URL", "http://qt.invalid")
	t.Setenv("QT_TOKEN", "qt_envenvenvenv")
	repo = newRepo(t, "")
	t.Chdir(repo)
	return home, repo, log
}

func writeFile(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readLog(t *testing.T, log string) string {
	t.Helper()
	b, err := os.ReadFile(log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// claudeWant is the entry qt mcp setup gives Claude Code for args.
func claudeWant(args ...string) string {
	b, _ := json.Marshal(map[string]any{"type": "stdio", "command": qtCommand(), "args": append([]string{"mcp"}, args...)})
	return string(b)
}

const pastedEntry = `{"type":"http","url":"https://qt.example/mcp","headers":{"Authorization":"Bearer ` + pastedToken + `"}}`

// The user entry replaces a pasted-token one through claude mcp (remove,
// then add-json with the JSON as an argument), shows the change with the
// token masked, and never touches the other entry.
func TestMCPSetupClaudeUser(t *testing.T) {
	home, repo, log := setupEnv(t)
	cfg := filepath.Join(home, ".claude", ".claude.json")
	writeFile(t, cfg, `{"mcpServers":{"other":{"type":"stdio","command":"other-server"},"quick-ticket":`+pastedEntry+`}}`)

	out, _, err := run(newRoot(), "", "mcp", "setup", "claude")
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	want := "claude [" + repo + "] mcp remove --scope user quick-ticket\n" +
		"claude [" + repo + "] mcp add-json --scope user quick-ticket\n" +
		"json " + claudeWant() + "\n"
	if got := readLog(t, log); !sameCalls(got, want) {
		t.Fatalf("calls:\n%s\nwant:\n%s", got, want)
	}
	for _, s := range []string{"Claude Code (user, " + cfg + "): replaced quick-ticket", `-  "type": "http"`, `+  "type": "stdio"`, client.MaskToken(pastedToken), "Start a new Claude Code session"} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
	if strings.Contains(out, pastedToken) || strings.Contains(out, "other-server") {
		t.Errorf("output shows the token or another entry:\n%s", out)
	}
}

// sameCalls compares two logs whose add-json JSON may order keys
// differently.
func sameCalls(a, b string) bool {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	if len(al) != len(bl) {
		return false
	}
	for i := range al {
		x, y := al[i], bl[i]
		if strings.HasPrefix(x, "json ") && strings.HasPrefix(y, "json ") {
			if !sameJSON(json.RawMessage(x[5:]), json.RawMessage(y[5:])) {
				return false
			}
		} else if x != y {
			return false
		}
	}
	return true
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// A failed add never leaves the user without an entry: the old one goes
// back, and if that fails too qt prints how to re-add it, token masked.
func TestMCPSetupClaudeRestore(t *testing.T) {
	home, _, log := setupEnv(t)
	writeFile(t, filepath.Join(home, ".claude", ".claude.json"), `{"mcpServers":{"quick-ticket":`+pastedEntry+`}}`)

	t.Setenv("FAKE_FAIL_ADDS", "1")
	_, _, err := run(newRoot(), "", "mcp", "setup", "claude")
	if err == nil || !strings.Contains(err.Error(), "the old entry is back as it was") || strings.Contains(err.Error(), "qt_failfail") {
		t.Fatalf("add fails: %v", err)
	}
	calls := readLog(t, log)
	if !strings.Contains(calls, "mcp remove --scope user quick-ticket\n") || !strings.HasSuffix(calls, "json "+pastedEntry+"\n") || strings.Count(calls, "add-json") != 2 {
		t.Fatalf("no restore of the old entry:\n%s", calls)
	}

	os.Remove(log)
	os.Remove(log + ".adds")
	t.Setenv("FAKE_FAIL_ADDS", "2")
	_, _, err = run(newRoot(), "", "mcp", "setup", "claude")
	want := `claude mcp add-json --scope user quick-ticket '{"type":"http","url":"https://qt.example/mcp","headers":{"Authorization":"Bearer <your token>"}}'`
	if err == nil || !strings.Contains(err.Error(), "putting the old entry back failed too") || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), pastedToken) {
		t.Fatalf("restore fails too: %v", err)
	}
}

// --dry-run shows the change but runs no client, writes nothing and signs
// nobody in; the old entry's server is the one it would sign in to.
func TestMCPSetupDryRun(t *testing.T) {
	home, _, log := setupEnv(t)
	t.Setenv("QT_URL", "")
	t.Setenv("QT_TOKEN", "")
	cfg := filepath.Join(home, ".claude", ".claude.json")
	body := `{"mcpServers":{"quick-ticket":` + pastedEntry + `}}`
	writeFile(t, cfg, body)

	out, _, err := run(newRoot(), "", "mcp", "setup", "claude", "opencode", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"Would sign in to https://qt.example\n", "): would have replaced quick-ticket", "OpenCode (user, " + filepath.Join(home, ".config", "opencode", "opencode.json") + "): would have added quick-ticket"} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
	if calls := readLog(t, log); calls != "" {
		t.Errorf("clients ran:\n%s", calls)
	}
	if b, _ := os.ReadFile(cfg); string(b) != body {
		t.Errorf("config changed: %s", b)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "qt", "config.json")); !os.IsNotExist(err) {
		t.Errorf("a login was saved: %v", err)
	}
}

// OpenCode's user entry goes through opencode mcp add --global; qt reads
// its config (JSONC too) to show the change, says when nothing changes,
// and names a same-named entry that wins elsewhere.
func TestMCPSetupOpenCodeUser(t *testing.T) {
	home, repo, log := setupEnv(t)
	dir := filepath.Join(home, ".config", "opencode")
	writeFile(t, filepath.Join(dir, "opencode.json"), `{"mcp":{"servers":{"other":{"type":"remote","url":"https://o"},"quick-ticket":{"type":"remote","url":"https://qt.example/mcp"}}}}`)
	writeFile(t, filepath.Join(dir, "opencode.jsonc"), `{
  // the comment says "quick-ticket": not a key
  "mcp": {"servers": {"quick-ticket": {"type": "local", "command": ["old"],},},}, /* trailing */
}`)

	out, _, err := run(newRoot(), "", "mcp", "setup", "opencode")
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	if got, want := readLog(t, log), "opencode ["+repo+"] mcp add --global quick-ticket -- "+qtCommand()+" mcp\n"; got != want {
		t.Fatalf("calls %q, want %q", got, want)
	}
	for _, s := range []string{"OpenCode (user, " + filepath.Join(dir, "opencode.json") + "): replaced quick-ticket", `-  "type": "remote"`, "Note: " + filepath.Join(dir, "opencode.jsonc") + " also has a quick-ticket"} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}

	os.Remove(log)
	os.Remove(filepath.Join(dir, "opencode.jsonc"))
	writeFile(t, filepath.Join(dir, "opencode.json"), `{"mcp":{"servers":{"quick-ticket":{"type":"local","command":[`+mustJSON(qtCommand())+`,"mcp"]}}}}`)
	if out, _, err = run(newRoot(), "", "mcp", "setup", "opencode"); err != nil || !strings.Contains(out, "quick-ticket is already set up") || readLog(t, log) != "" {
		t.Fatalf("set up again: %v %q %q", err, out, readLog(t, log))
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
	want := "claude [" + repo + "] mcp add-json --scope project quick-ticket\n" +
		"json " + entry + "\n" +
		"opencode [" + repo + "] mcp add quick-ticket --env K=V -- " + qtCommand() + " mcp --as w1\n"
	if got := readLog(t, log); !sameCalls(got, want) {
		t.Fatalf("calls:\n%s\nwant:\n%s", got, want)
	}
	for _, s := range []string{"Claude Code (project, " + filepath.Join(repo, ".mcp.json") + "): added quick-ticket", "approve quick-ticket when the next session starts", "OpenCode (project, " + filepath.Join(repo, "opencode.json") + "): added quick-ticket"} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
	if strings.Contains(out, `"other"`) {
		t.Errorf("output names the other entry:\n%s", out)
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
// file, with a note on worktrees. With no client named, every supported
// one on PATH is set up.
func TestMCPSetupLocalBoard(t *testing.T) {
	home, repo, log := setupEnv(t)
	t.Setenv("QT_URL", "")
	t.Setenv("QT_TOKEN", "")
	writeFile(t, boardDB(repo), "")
	key, _ := filepath.EvalSymlinks(repo)
	cfg := filepath.Join(home, ".claude", ".claude.json")
	writeFile(t, cfg, `{"projects":{`+mustJSON(key)+`:{"mcpServers":{"quick-ticket":`+pastedEntry+`}}}}`)

	out, _, err := run(newRoot(), "", "mcp", "setup")
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	want := "claude [" + repo + "] mcp remove --scope local quick-ticket\n" +
		"claude [" + repo + "] mcp add-json --scope local quick-ticket\n" +
		"json " + claudeWant() + "\n" +
		"opencode [" + repo + "] mcp add quick-ticket -- " + qtCommand() + " mcp\n"
	if got := readLog(t, log); !sameCalls(got, want) {
		t.Fatalf("calls:\n%s\nwant:\n%s", got, want)
	}
	for _, s := range []string{"Local board " + boardDB(repo) + ": no sign-in needed\n", "Claude Code (local, " + cfg + "): replaced quick-ticket", "the local entry wins in this repo", "OpenCode (project, " + filepath.Join(repo, "opencode.json") + "): added quick-ticket", "new worktrees get it once it's committed"} {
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
	want = "claude [" + wt + "] mcp remove --scope local quick-ticket\n" +
		"claude [" + wt + "] mcp add-json --scope local quick-ticket\n" +
		"json " + claudeWant() + "\n" +
		"opencode [" + wt + "] mcp add quick-ticket -- " + qtCommand() + " mcp\n"
	if got := readLog(t, log); !sameCalls(got, want) {
		t.Fatalf("calls in a worktree:\n%s\nwant:\n%s", got, want)
	}
	if !strings.Contains(out, "OpenCode (project, "+filepath.Join(wt, "opencode.jsonc")+"): added quick-ticket") || strings.Contains(out, "once it's committed") {
		t.Errorf("worktree output:\n%s", out)
	}
	t.Chdir(repo)

	// --scope user still writes the user entry; --as and --env don't go in it.
	os.Remove(log)
	if _, _, err := run(newRoot(), "", "mcp", "setup", "claude", "--scope", "user"); err != nil || !strings.Contains(readLog(t, log), "add-json --scope user quick-ticket") {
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
	t.Setenv("QT_URL", "")
	t.Setenv("QT_TOKEN", "")

	if _, _, err := run(newRoot(), "", "mcp", "setup", "claude", "--url", srvURL); err == nil || !strings.Contains(err.Error(), "pass --token-stdin") || !strings.Contains(err.Error(), "sign in with qt auth login, then run qt mcp setup again") {
		t.Fatalf("no login, no OIDC, no terminal: %v", err)
	}
	writeFile(t, filepath.Join(home, ".config", "qt", "config.json"), `{"url":"`+srvURL+`","token":"qt_revokedrevokedrevoked"}`)
	_, stderr, err := run(newRoot(), "", "mcp", "setup", "claude")
	if err == nil || !strings.Contains(err.Error(), "pass --token-stdin") || !strings.Contains(stderr, "The saved login for "+srvURL+" no longer works") {
		t.Fatalf("rejected login: %v %q", err, stderr)
	}
	if calls := readLog(t, log); calls != "" {
		t.Errorf("clients ran:\n%s", calls)
	}
}

// On a fresh machine setup takes one device approval, saves the login, and
// then registers the server.
func TestMCPSetupDeviceLogin(t *testing.T) {
	srvURL, tok := hostedEnv(t, withOIDC)
	_, repo, log := setupEnv(t)
	t.Setenv("QT_URL", "")
	t.Setenv("QT_TOKEN", "")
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
	cmd.SetArgs([]string{"mcp", "setup", "claude", "--url", srvURL})
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	done := make(chan error, 1)
	go func() { done <- cmd.Execute() }()
	approveDevice(t, srvURL, tok, &stderr, &opened)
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
	if out := stdout.String(); !strings.HasPrefix(out, "Logged in to "+srvURL) || !strings.Contains(out, "added quick-ticket") {
		t.Errorf("output: %s", out)
	}
	if calls := readLog(t, log); !sameCalls(calls, "claude ["+repo+"] mcp add-json --scope user quick-ticket\njson "+claudeWant()+"\n") {
		t.Errorf("calls:\n%s", readLog(t, log))
	}
}
