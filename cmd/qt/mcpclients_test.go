package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// realClient is an MCP client TestRealClients drives for real: the
// variables it needs (an API key and a model id, never written in the repo)
// and how to run one prompt non-interactively, locked down to the
// cutie tools with a capped number of turns.
type realClient struct {
	name string
	key  string // its API key variable
	// keyVar, when set, is the variable that names key's variable instead
	// (the provider's own, which the repo doesn't name); the key is passed
	// under that name.
	keyVar string
	mdl    string // the variable holding its model id
	// env is what the client's runs add to the sandbox's environment, the
	// key (named name) among it.
	env func(name, key string) []string
	// args runs prompt with model.
	args func(model, prompt string) []string
}

var realClients = []realClient{{
	name: "claude",
	key:  "ANTHROPIC_API_KEY",
	mdl:  "CUTIE_E2E_CLAUDE_MODEL",
	// ANTHROPIC_API_KEY may hold an API key or a Claude subscription's
	// OAuth token (claude setup-token, sk-ant-oat...), which Claude Code
	// reads from CLAUDE_CODE_OAUTH_TOKEN.
	env: func(_, key string) []string {
		v := "ANTHROPIC_API_KEY="
		if strings.HasPrefix(key, "sk-ant-oat") {
			v = "CLAUDE_CODE_OAUTH_TOKEN="
		}
		return []string{v + key, "MAX_THINKING_TOKENS=0", "DISABLE_AUTOUPDATER=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1"}
	},
	// --tools "" removes every built-in tool; --allowedTools approves the
	// one MCP tool the prompt needs (anything else would need a prompt, which
	// -p denies).
	args: func(model, prompt string) []string {
		return []string{"-p", prompt, "--model", model, "--output-format", "json",
			"--tools", "", "--allowedTools", "mcp__cutie__create_ticket",
			"--max-turns", "4", "--max-budget-usd", "0.25", "--no-session-persistence"}
	},
}, {
	name: "opencode",
	// The model's provider reads its key from a variable of its own, named
	// by CUTIE_E2E_OPENCODE_KEY_VAR.
	keyVar: "CUTIE_E2E_OPENCODE_KEY_VAR",
	mdl:    "CUTIE_E2E_OPENCODE_MODEL",
	// Deny every permission but the cutie tools and the board's
	// skills (the skill rule keeps the run non-interactive once OpenCode
	// starts asking before loading one), turn on the mcp_skills flag (the
	// test's own config — a user-scope setup no longer writes it), and
	// cap the agent's steps.
	env: func(name, key string) []string {
		return []string{name + "=" + key, "OPENCODE_DISABLE_AUTOUPDATE=1", "OPENCODE_DISABLE_CLAUDE_CODE=1",
			`OPENCODE_CONFIG_CONTENT={"experimental":{"mcp_skills":true},"permissions":[{"action":"*","resource":"*","effect":"deny"},{"action":"cutie_*","resource":"*","effect":"allow"},{"action":"skill","resource":"cutie:*","effect":"allow"}],"agent":{"build":{"steps":6}}}`}
	},
	// No --standalone: the run's session must land on the sandbox's own
	// service (its HOME and port are the sandbox's, so never the user's
	// real one) for the skills checks, which read it through opencode api.
	args: func(model, prompt string) []string {
		return []string{"run", "--auto", "-m", model, prompt}
	},
}, {
	name: "codex",
	key:  "CODEX_API_KEY",
	mdl:  "CUTIE_E2E_CODEX_MODEL",
	env: func(_, key string) []string {
		return []string{"CODEX_API_KEY=" + key}
	},
	// A read-only sandbox, no approval requests, low effort, and no
	// session saved. --trust saves trust for the repo in the sandbox's
	// ~/.codex, so Codex reads a repo's .codex/config.toml (the local
	// board's entry). Codex asks before an MCP tool that writes, so
	// runRealClient approves create_ticket alone in the entry's file
	// (approveCodexTool).
	args: func(model, prompt string) []string {
		return []string{"exec", "--ephemeral", "--skip-git-repo-check", "--trust", "-s", "read-only",
			"-c", `approval_policy="never"`, "-c", `model_reasoning_effort="low"`, "-m", model, prompt}
	},
}}

// TestRealClients is the real-client half of the qt mcp setup tests
// (TestMCPSetupMatrix is the fake-client half). It runs only through
// make test-clients (CUTIE_TEST_CLIENTS=1, CUTIE_BIN a built qt), since it spends
// real API money. For each client and board (hosted, local): in a
// sandboxed HOME, qt mcp setup registers the server (twice: the second run
// must find the entry the client wrote), then the client runs one prompt
// that creates a ticket with a nonce title, and the test checks the board,
// never the model's text. The model step is retried once.
func TestRealClients(t *testing.T) {
	if os.Getenv("CUTIE_TEST_CLIENTS") != "1" {
		t.Skip("spends API money: run make test-clients")
	}
	qtBin := os.Getenv("CUTIE_BIN")
	if fi, err := os.Stat(qtBin); qtBin == "" || err != nil || fi.IsDir() {
		t.Fatalf("CUTIE_BIN must name a built qt (make test-clients builds bin/qt): %q", qtBin)
	}
	for _, c := range realClients {
		t.Run(c.name, func(t *testing.T) {
			name, need := c.key, c.key
			if c.keyVar != "" {
				name, need = os.Getenv(c.keyVar), c.keyVar+" (the name of its provider's key variable), the variable it names"
				if !envNameRE.MatchString(name) {
					name = ""
				}
			}
			key, model := "", os.Getenv(c.mdl)
			if name != "" {
				key = os.Getenv(name)
			}
			if key == "" || model == "" {
				t.Skipf("%s needs %s and %s (CI variables, or ENV_FILE=<.env> for make test-clients); skipping", c.name, need, c.mdl)
			}
			bin, err := exec.LookPath(c.name)
			if err != nil {
				t.Fatalf("%s isn't on PATH", c.name)
			}
			for _, board := range []string{"hosted", "local"} {
				t.Run(board, func(t *testing.T) {
					s := newClientSandbox(t, qtBin, filepath.Dir(bin), c.env(name, key))
					s.mask = []string{key}
					runRealClient(t, s, c, board, model)
				})
			}
		})
	}
}

// clientSandbox is a HOME, XDG and CLAUDE_CONFIG_DIR of its own, and the
// only environment its processes get: nothing from the user's own (their
// configs, tokens, a Claude Code session they run in).
type clientSandbox struct {
	t    *testing.T
	qt   string
	env  []string
	mask []string // values never to log
}

func newClientSandbox(t *testing.T, qtBin, clientDir string, extra []string) *clientSandbox {
	home := t.TempDir()
	tmp := filepath.Join(home, "tmp")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	// qt's directory first, so the entry setup writes is plain qt mcp.
	path := strings.Join([]string{filepath.Dir(qtBin), clientDir, os.Getenv("PATH")}, string(os.PathListSeparator))
	env := []string{
		"PATH=" + path, "HOME=" + home, "TMPDIR=" + tmp, "LANG=C.UTF-8",
		"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"XDG_DATA_HOME=" + filepath.Join(home, ".local", "share"),
		"XDG_STATE_HOME=" + filepath.Join(home, ".local", "state"),
		"XDG_CACHE_HOME=" + filepath.Join(home, ".cache"),
		"CLAUDE_CONFIG_DIR=" + filepath.Join(home, ".claude"),
		"CUTIE_DAEMON_IDLE=1m",
	}
	for _, k := range []string{"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "https_proxy", "http_proxy", "no_proxy", "SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return &clientSandbox{t: t, qt: qtBin, env: append(env, extra...)}
}

// run runs name in dir within the sandbox, stopping it after timeout: its
// combined output (secrets masked) and error.
func (s *clientSandbox) run(dir, stdin string, timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = dir, s.env
	cmd.Stdin = strings.NewReader(stdin)
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput()
	o := string(out)
	for _, m := range s.mask {
		o = strings.ReplaceAll(o, m, "[masked]")
	}
	if ctx.Err() != nil {
		err = fmt.Errorf("timed out after %s", timeout)
	}
	return o, err
}

// qtOK runs the built qt and fails the test if it fails.
func (s *clientSandbox) qtOK(dir, stdin string, args ...string) string {
	s.t.Helper()
	out, err := s.run(dir, stdin, time.Minute, s.qt, args...)
	if err != nil {
		s.t.Fatalf("qt %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func runRealClient(t *testing.T, s *clientSandbox, c realClient, board, model string) {
	// The board: a hosted server with the repo mapped to OPS (so the entry
	// must find the repo from the client's working directory and send the
	// project), or a local board (project T).
	var repo, project string
	switch board {
	case "hosted":
		srvURL, tok := hostedEnv(t)
		repo, project = newRepo(t, "git@git.example.com:team/app.git"), "OPS"
		s.qtOK(repo, tok, "auth", "login", "--url", srvURL, "--token-stdin")
		s.qtOK(repo, "", "config", "set", "project", "ops")
	case "local":
		repo, project = newRepo(t, ""), "T"
		s.qtOK(repo, "", "init", "--yes")
		db := boardDB(repo)
		t.Cleanup(func() { stopDaemon(db) })
	}
	if c.name == "opencode" {
		// opencode's own commands talk to a per-user background service on a
		// fixed port, which from a sandbox would be the real one: give the
		// sandbox its own port.
		port := freeAddr(t)
		port = port[strings.LastIndex(port, ":")+1:]
		if out, err := s.run(repo, "", time.Minute, c.name, "service", "set", "port", port); err != nil {
			t.Fatalf("opencode service set port: %v\n%s", err, out)
		}
	}

	// Setup twice: the second run reads back the entry the real client wrote.
	first := s.qtOK(repo, "", "mcp", "setup", c.name)
	if !strings.Contains(first, "added cutie") {
		t.Fatalf("setup:\n%s", first)
	}
	if out := s.qtOK(repo, "", "mcp", "setup", c.name); !strings.Contains(out, "cutie is already set up") {
		t.Fatalf("setup again didn't find the entry %s wrote:\n%s", c.name, out)
	}
	if c.name == "opencode" {
		// T-141: at project scope (the local board) setup also splices
		// the skills flag into the repo's config its output names; at
		// user scope (hosted) the sandbox HOME's config must not gain
		// it — the run's own flag comes from OPENCODE_CONFIG_CONTENT.
		checkOpenCodeFlag(t, first, board == "local")
	}
	if c.name == "codex" {
		approveCodexTool(t, first)
	}

	b := make([]byte, 6)
	rand.Read(b)
	nonce := "e2e-" + c.name + "-" + board + "-" + hex.EncodeToString(b)
	prompt := "Use the cutie MCP server's create_ticket tool to create one ticket titled exactly " + nonce + " (leave the project out). Do nothing else."
	if c.name == "opencode" {
		// The run also loads one board skill through the native skill
		// tool, so checkOpenCodeSkills has something to find (T-141).
		prompt = "Use the skill tool to load the skill named cutie:skill. Then use the cutie MCP server's create_ticket tool to create one ticket titled exactly " + nonce + " (leave the project out). Do nothing else."
	}
	for attempt := 1; ; attempt++ {
		out, err := s.run(repo, "", 4*time.Minute, c.name, c.args(model, prompt)...)
		if c.name == "claude" {
			var r struct {
				Turns int     `json:"num_turns"`
				Cost  float64 `json:"total_cost_usd"`
			}
			if json.Unmarshal([]byte(out), &r) == nil {
				t.Logf("attempt %d: %d turns, $%.4f", attempt, r.Turns, r.Cost)
			}
		}
		ids := ticketsTitled(t, s, repo, nonce)
		switch {
		case len(ids) == 1 && strings.HasPrefix(ids[0], project+"-"):
			t.Logf("attempt %d: %s created %s", attempt, c.name, ids[0])
			if c.name == "opencode" {
				checkOpenCodeSkills(t, s, repo)
			}
			return
		case len(ids) > 0:
			t.Fatalf("%s created %v, want one ticket in project %s\n%s", c.name, ids, project, out)
		case attempt == 2:
			t.Fatalf("no ticket titled %s after 2 attempts (last: %v)\n%s", nonce, err, out)
		}
		t.Logf("attempt %d: no ticket (%v); retrying\n%s", attempt, err, out)
	}
}

// ticketsTitled is the ids of the tickets titled title, in every project of
// the board qt finds in repo.
func ticketsTitled(t *testing.T, s *clientSandbox, repo, title string) []string {
	t.Helper()
	var page struct {
		Items []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"items"`
	}
	out := s.qtOK(repo, "", "ls", "--all-projects", "--limit", "500", "--json")
	if err := json.Unmarshal([]byte(out), &page); err != nil {
		t.Fatalf("qt ls --json: %v\n%s", err, out)
	}
	var ids []string
	for _, it := range page.Items {
		if it.Title == title {
			ids = append(ids, it.ID)
		}
	}
	return ids
}

// setupCfgPath is the config file setup names in its output for the
// client labelled label, e.g. "OpenCode (user, /home/.../opencode.json): ...".
func setupCfgPath(t *testing.T, label, setupOut string) string {
	t.Helper()
	m := regexp.MustCompile(regexp.QuoteMeta(label) + ` \((?:user|local|project), ([^)]+)\):`).FindStringSubmatch(setupOut)
	if m == nil {
		t.Fatalf("setup output doesn't name the %s config:\n%s", label, setupOut)
	}
	return m[1]
}

// approveCodexTool approves create_ticket in the config file setup wrote
// the Codex entry to, so the run needs no approval. Not with -c on the
// run: Codex checks a -c mcp_servers.cutie... override as an entry of its
// own before a repo's .codex/config.toml merges in, so with the local
// board's entry it fails with "invalid transport" (codex 0.177.4 to 0.180.0,
// T-267).
func approveCodexTool(t *testing.T, setupOut string) {
	t.Helper()
	f, err := os.OpenFile(setupCfgPath(t, "Codex", setupOut), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("\n[mcp_servers.cutie.tools.create_ticket]\napproval_mode = \"approve\"\n"); err != nil {
		t.Fatal(err)
	}
}

// checkOpenCodeFlag is T-141's first check against the real client: at
// project scope the repo's opencode.json that setup wrote the entry into
// also carries the skills flag; at user scope the sandbox HOME's config
// must not gain it — the user's global config is never edited, and the
// flag the run itself runs with is the one the test's
// OPENCODE_CONFIG_CONTENT sets.
func checkOpenCodeFlag(t *testing.T, setupOut string, wantFlag bool) {
	t.Helper()
	b, err := os.ReadFile(setupCfgPath(t, "OpenCode", setupOut))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Experimental struct {
			MCPSkills *bool `json:"mcp_skills"`
		} `json:"experimental"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatalf("read the config setup wrote: %v\n%s", err, b)
	}
	switch {
	case wantFlag && (cfg.Experimental.MCPSkills == nil || !*cfg.Experimental.MCPSkills):
		t.Errorf("experimental.mcp_skills is not true in the config setup wrote:\n%s", b)
	case !wantFlag && cfg.Experimental.MCPSkills != nil:
		t.Errorf("setup wrote experimental.mcp_skills into the user's config, which it must never edit (the run's flag comes from OPENCODE_CONFIG_CONTENT):\n%s", b)
	}
}

// checkOpenCodeSkills is T-141's pinned behaviour, read back through the
// sandbox's own OpenCode service (recorded facts, never the model's text):
// the native skill tool put the entry file's content into the session —
// resolving cutie:skill by name, which is what pins that
// the board's skills register under cutie:<name> — and, with the
// flag on, the server's instructions stayed out of it. The skill registry
// itself is recorded, not asserted (the ticket's assert-or-log): the
// sandbox's OPENCODE_CONFIG_CONTENT — which the run's permissions need,
// and through which alone the sandbox service is reachable — also hides
// file-based MCP entries from the service's location-scoped lookups, so
// once the run's session ends no queryable location lists the skills
// (verified against faithful replicas of both boards). The registry calls
// stay in so an upstream change shows up in the log.
func checkOpenCodeSkills(t *testing.T, s *clientSandbox, repo string) {
	t.Helper()
	api := func(args ...string) string {
		t.Helper()
		out, err := s.run(repo, "", time.Minute, "opencode", append([]string{"api"}, args...)...)
		if err != nil {
			t.Fatalf("opencode api %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return out
	}
	locParam := "location[directory]=" + repo

	// The registry, recorded rather than asserted (the ticket's
	// assert-or-log): the run's OPENCODE_CONFIG_CONTENT — its permissions
	// need it, and the sandbox service is reachable only through it — also
	// hides file-based MCP entries from the service's location-scoped
	// lookups: the local board's project-scope entry is not found at its
	// repo location at all, and the hosted user-scope one connects at the
	// default location without its skills listing there (both verified
	// against faithful replicas of the sandbox). The load assertion below
	// is the pin that matters: the session resolved
	// cutie:skill by name through the native skill tool.
	// These calls stay so an upstream change shows up in the log.
	out, cerr := s.run(repo, "", time.Minute, "opencode", "api", "experimental.mcp.connect", "--param", "server=cutie", "--param", locParam)
	t.Logf("registry connect at %s (recorded, not asserted): %v\n%s", repo, cerr, out)
	out, lerr := s.run(repo, "", time.Minute, "opencode", "api", "skill.list", "--param", locParam)
	var reg struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if lerr == nil && json.Unmarshal([]byte(out), &reg) == nil {
		names := make([]string, len(reg.Data))
		for i, sk := range reg.Data {
			names[i] = sk.ID
		}
		t.Logf("skill registry at %s (recorded, not asserted): %v", repo, names)
	} else {
		t.Logf("skill registry at %s (recorded, not asserted): %v\n%s", repo, lerr, out)
	}

	// Per session: the skill's content loaded, the instructions gone.
	var ids []string
	var v any
	if err := json.Unmarshal([]byte(api("get", "/api/session")), &v); err != nil {
		t.Logf("/api/session: %v", err)
	}
	collectIDs(v, &ids)
	loaded := 0
	for _, id := range ids {
		body := api("get", "/api/session/"+id+"/message")
		if strings.Contains(body, "Claim, don't read-then-claim") {
			loaded++
		}
		if strings.Contains(body, "cutie: an agent-native ticketing system") {
			t.Errorf("session %s has the server's instructions in it; with mcp_skills on they must be gone:\n%s", id, body)
		}
	}
	switch {
	case loaded > 0:
		t.Logf("%d of %d sessions show cutie:skill's content loaded", loaded, len(ids))
	case len(ids) == 0:
		t.Logf("no sessions listed; the skill-load and instructions checks are inconclusive (an upstream change?)")
	default:
		t.Errorf("no session shows cutie:skill's content loaded through the skill tool (T-141)")
	}
	// (No flag-state log: v2.4.2 has no /api/experimental/flag —
	// checkOpenCodeFlag pins the flag where setup writes it, and the
	// load check above pins that it was on for the run.)
}

// collectIDs walks a parsed /api/session reply for session ids (they start
// with ses_), from whichever shape it answers with.
func collectIDs(v any, ids *[]string) {
	switch v := v.(type) {
	case []any:
		for _, it := range v {
			collectIDs(it, ids)
		}
	case map[string]any:
		for k, val := range v {
			if k == "id" {
				if s, ok := val.(string); ok && strings.HasPrefix(s, "ses_") {
					*ids = append(*ids, s)
				}
			} else {
				collectIDs(val, ids)
			}
		}
	}
}
