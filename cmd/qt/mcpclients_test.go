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
	"strings"
	"testing"
	"time"
)

// realClient is an MCP client TestRealClients drives for real: the
// variables it needs (an API key and a model id, never written in the repo)
// and how to run one prompt non-interactively, locked down to the
// quick-ticket tools with a capped number of turns.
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
	mdl:  "QT_E2E_CLAUDE_MODEL",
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
			"--tools", "", "--allowedTools", "mcp__quick-ticket__create_ticket",
			"--max-turns", "4", "--max-budget-usd", "0.25", "--no-session-persistence"}
	},
}, {
	name: "opencode",
	// The model's provider reads its key from a variable of its own, named
	// by QT_E2E_OPENCODE_KEY_VAR.
	keyVar: "QT_E2E_OPENCODE_KEY_VAR",
	mdl:    "QT_E2E_OPENCODE_MODEL",
	// Deny every permission but the quick-ticket tools, and cap the agent's
	// steps.
	env: func(name, key string) []string {
		return []string{name + "=" + key, "OPENCODE_DISABLE_AUTOUPDATE=1", "OPENCODE_DISABLE_CLAUDE_CODE=1",
			`OPENCODE_CONFIG_CONTENT={"permission":{"*":"deny","quick-ticket_*":"allow"},"agent":{"build":{"steps":4}}}`}
	},
	// --standalone: a private server, never the per-user background service.
	args: func(model, prompt string) []string {
		return []string{"run", "--standalone", "--auto", "-m", model, prompt}
	},
}}

// TestRealClients is the real-client half of the qt mcp setup tests
// (TestMCPSetupMatrix is the fake-client half). It runs only through
// make test-clients (QT_TEST_CLIENTS=1, QT_BIN a built qt), since it spends
// real API money. For each client and board (hosted, local): in a
// sandboxed HOME, qt mcp setup registers the server (twice: the second run
// must find the entry the client wrote), then the client runs one prompt
// that creates a ticket with a nonce title, and the test checks the board,
// never the model's text. The model step is retried once.
func TestRealClients(t *testing.T) {
	if os.Getenv("QT_TEST_CLIENTS") != "1" {
		t.Skip("spends API money: run make test-clients")
	}
	qtBin := os.Getenv("QT_BIN")
	if fi, err := os.Stat(qtBin); qtBin == "" || err != nil || fi.IsDir() {
		t.Fatalf("QT_BIN must name a built qt (make test-clients builds bin/qt): %q", qtBin)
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
		"QT_DAEMON_IDLE=1m",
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
	if out := s.qtOK(repo, "", "mcp", "setup", c.name); !strings.Contains(out, "added quick-ticket") {
		t.Fatalf("setup:\n%s", out)
	}
	if out := s.qtOK(repo, "", "mcp", "setup", c.name); !strings.Contains(out, "quick-ticket is already set up") {
		t.Fatalf("setup again didn't find the entry %s wrote:\n%s", c.name, out)
	}

	b := make([]byte, 6)
	rand.Read(b)
	nonce := "e2e-" + c.name + "-" + board + "-" + hex.EncodeToString(b)
	prompt := "Use the quick-ticket MCP server's create_ticket tool to create one ticket titled exactly " + nonce + " (leave the project out). Do nothing else."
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
	out := s.qtOK(repo, "", "ls", "--all-projects", "--no-replica", "--limit", "500", "--json")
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
