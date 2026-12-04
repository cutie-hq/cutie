package mcpsetup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cutie-hq/cutie/internal/client"
)

// codexGetJSON is what codex mcp get --json prints for an entry with
// transport.
func codexGetJSON(transport string) string {
	return `{"name":"cutie","enabled":true,"disabled_reason":null,"transport":` + transport + `,"enabled_tools":null,"disabled_tools":null,"startup_timeout_sec":null,"tool_timeout_sec":null}`
}

// Codex's user entry is read with codex mcp get (run in CODEX_HOME, so
// no repo's entry stands in for it) and written with codex mcp add; a
// pasted-token entry is replaced with the token masked, and a second run
// finds nothing to change. A repo's entry that wins is named.
func TestCodexUser(t *testing.T) {
	home, dir, log := setupEnv(t)
	cxHome := filepath.Join(home, ".codex")
	cfg := filepath.Join(cxHome, "config.toml")
	writeFile(t, cfg, "[mcp_servers.cutie]\nurl = \"https://cutie.example/mcp\"\n")
	writeFile(t, filepath.Join(cxHome, "fake-get.json"), codexGetJSON(`{"type":"streamable_http","url":"https://cutie.example/mcp","bearer_token_env_var":null,"http_headers":{"Authorization":"Bearer `+pastedToken+`"},"env_http_headers":null,"http_headers_helper_env_vars":[],"http_headers_helper":null}`))

	tg, out, err := setup(t, codexClient{}, userSpot(dir))
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	if got := PreviousURL([]*Target{tg}); got != "https://cutie.example" {
		t.Errorf("PreviousURL = %q", got)
	}
	want := "codex [" + cxHome + "] {" + cxHome + "} mcp get cutie --json\n" +
		"codex [" + dir + "] {" + cxHome + "} mcp add cutie -- qt mcp\n"
	if got := readLog(t, log); got != want {
		t.Fatalf("calls:\n%s\nwant:\n%s", got, want)
	}
	for _, s := range []string{"Codex (user, " + cfg + "): replaced cutie", `-  "url": "https://cutie.example/mcp"`, `+  "command": "qt"`, client.MaskToken(pastedToken), "rewrote the whole [mcp_servers.cutie] table", "Start a new Codex session"} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
	if strings.Contains(out, pastedToken) || strings.Contains(out, "streamable_http") || strings.Contains(out, "Note:") {
		t.Errorf("output shows the token, the transport type or a note:\n%s", out)
	}

	// Set up again: the entry codex wrote is the one wanted.
	os.Remove(log)
	writeFile(t, filepath.Join(cxHome, "fake-get.json"), codexGetJSON(`{"type":"stdio","command":"qt","args":["mcp"],"env":null,"env_vars":[],"cwd":null}`))
	// A repo's entry wins once Codex trusts the repo.
	repoHome := filepath.Join(dir, ".codex")
	writeFile(t, filepath.Join(repoHome, "config.toml"), "[mcp_servers.cutie]\ncommand = \"qt\"\n")
	writeFile(t, filepath.Join(repoHome, "fake-get.json"), codexGetJSON(`{"type":"stdio","command":"qt","args":[]}`))
	_, out, err = setup(t, codexClient{}, userSpot(dir))
	if err != nil || !strings.Contains(out, "Codex (user, "+cfg+"): cutie is already set up") || !strings.Contains(out, "Note: "+filepath.Join(repoHome, "config.toml")+" has a project cutie") {
		t.Fatalf("set up again: %v\n%s", err, out)
	}
	if strings.Contains(readLog(t, log), "mcp add") {
		t.Errorf("an unchanged entry was written again:\n%s", readLog(t, log))
	}
	if _, err := os.Stat(filepath.Join(repoHome, "tmp")); !os.IsNotExist(err) {
		t.Errorf("reading the repo's entry left %s/tmp behind: %v", repoHome, err)
	}

	// Run from ~ (no repo), the "repo's" .codex is Codex's own home: its
	// entry is the user one, never reported as a project entry.
	_, out, err = setup(t, codexClient{}, userSpot(home))
	if err != nil || !strings.Contains(out, "cutie is already set up") || strings.Contains(out, "project cutie") {
		t.Fatalf("set up from ~: %v\n%s", err, out)
	}
}

// A repo's entry (local or project scope) is <repo>/.codex/config.toml,
// written by codex mcp add with CODEX_HOME pointed at the repo's .codex.
// The tmp/ Codex makes there goes again unless it was there before, and
// setup says the file must be committed and the project trusted.
func TestCodexProject(t *testing.T) {
	_, dir, log := setupEnv(t)
	repoHome := filepath.Join(dir, ".codex")
	s := projectSpot(dir)
	s.Scope = "local"
	s.Command = []string{"qt", "mcp", "--as", "w1"}
	s.Env = map[string]string{"B": "2", "A": "1"}

	_, out, err := setup(t, codexClient{}, s)
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	if got, want := readLog(t, log), "codex ["+dir+"] {"+repoHome+"} mcp add cutie --env A=1 --env B=2 -- qt mcp --as w1\n"; got != want {
		t.Fatalf("calls %q, want %q", got, want)
	}
	for _, s := range []string{"Codex (project, " + filepath.Join(repoHome, "config.toml") + "): added cutie", "new worktrees get it once it's committed", "only in a project it trusts"} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
	if _, err := os.Stat(filepath.Join(repoHome, "tmp")); !os.IsNotExist(err) {
		t.Errorf("setup left %s/tmp behind: %v", repoHome, err)
	}

	// A tmp/ that was there already stays.
	writeFile(t, filepath.Join(repoHome, "tmp", "keep"), "")
	if _, out, err = setup(t, codexClient{}, s); err != nil {
		t.Fatalf("setup again: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(repoHome, "tmp", "keep")); err != nil {
		t.Errorf("setup removed a tmp/ it didn't make: %v", err)
	}
}

// Codex starts MCP servers with a fixed environment, so a board or config
// directory that only this shell's environment names gets a note, unless
// -e carries it into the entry.
func TestCodexEnvNote(t *testing.T) {
	home, dir, _ := setupEnv(t)
	t.Setenv("CUTIE_URL", "https://cutie.example")
	t.Setenv("CUTIE_TOKEN", "")
	t.Setenv("CUTIE_DB", "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "elsewhere"))
	_, out, err := setup(t, codexClient{}, userSpot(dir))
	if err != nil || !strings.Contains(out, "Note: Codex starts MCP servers with only HOME, PATH and a few basics, so CUTIE_URL, XDG_CONFIG_HOME from this shell won't reach qt mcp") {
		t.Fatalf("setup: %v\n%s", err, out)
	}

	s := projectSpot(dir)
	s.Env = map[string]string{"CUTIE_URL": "https://cutie.example", "XDG_CONFIG_HOME": filepath.Join(home, "elsewhere")}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	if _, out, err = setup(t, codexClient{}, s); err != nil || strings.Contains(out, "won't reach qt mcp") {
		t.Fatalf("with -e: %v\n%s", err, out)
	}
}
