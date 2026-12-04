package mcpsetup

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// codexClient is Codex, configured through codex mcp. Its CLI has no
// scope: it reads and writes $CODEX_HOME/config.toml, so a repo's entry
// (<repo>/.codex/config.toml) goes through the same CLI with CODEX_HOME
// pointed at the repo's .codex.
type codexClient struct{}

func (codexClient) name() string  { return "codex" }
func (codexClient) label() string { return "Codex" }

func (c codexClient) plan(s Spot) (*Target, error) {
	t := &Target{client: c, scope: s.Scope, dir: s.Root}
	e := struct {
		Command string            `json:"command"`
		Args    []string          `json:"args"`
		Env     map[string]string `json:"env,omitempty"`
	}{s.Command[0], s.Command[1:], s.Env}
	t.want, _ = json.Marshal(e)
	t.notes = codexEnvNotes(s.Env)
	repoHome := filepath.Join(s.Root, ".codex")
	var err error
	if t.scope != "user" {
		// Codex has no private per-repo scope: a local entry is the
		// project one, in the repo.
		t.scope = "project"
		t.file = filepath.Join(repoHome, "config.toml")
		if s.Main != "" && !gitTracked(s.Root, filepath.Join(".codex", "config.toml")) {
			t.notes = append(t.notes, "Codex has no private per-repo entry, so this one is .codex/config.toml in the repo: new worktrees get it once it's committed (or run qt mcp setup in each)")
		}
		t.notes = append(t.notes, "Codex reads a repo's .codex/config.toml only in a project it trusts (it asks the first time you start it there)")
		t.old, err = codexGet(repoHome, true)
		return t, err
	}
	home := codexHome()
	t.file = filepath.Join(home, "config.toml")
	if t.old, err = codexGet(home, false); err != nil {
		return t, err
	}
	// Run from the directory above Codex's home (~, with no repo), the
	// repo's .codex is that home: the user entry, not a project one.
	if repoHome != filepath.Clean(home) {
		if e, _ := codexGet(repoHome, true); e != nil {
			t.notes = append(t.notes, fmt.Sprintf("%s has a project cutie, which wins in this repo once Codex trusts it", filepath.Join(repoHome, "config.toml")))
		}
	}
	return t, nil
}

// write sets the entry with codex mcp add, which replaces a same-named
// entry in place and keeps the file's other tables and comments.
func (codexClient) write(t *Target) error {
	var e struct {
		Command string            `json:"command"`
		Args    []string          `json:"args"`
		Env     map[string]string `json:"env"`
	}
	json.Unmarshal(t.want, &e)
	args := []string{"mcp", "add", serverName}
	keys := make([]string, 0, len(e.Env))
	for k := range e.Env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		args = append(args, "--env", k+"="+e.Env[k])
	}
	args = append(append(args, "--", e.Command), e.Args...)
	if t.scope == "user" {
		return runClientEnv(t.dir, nil, "codex", args...)
	}
	home := filepath.Dir(t.file)
	if err := os.MkdirAll(home, 0o755); err != nil {
		return err
	}
	return withRepoCodexHome(home, func() error {
		return runClientEnv(t.dir, []string{"CODEX_HOME=" + home}, "codex", args...)
	})
}

// afterWrite says what a replace lost: codex mcp add rewrites the whole
// table, dropping keys added there by hand, which codex mcp get doesn't
// show, so the change setup printed couldn't either.
func (codexClient) afterWrite(t *Target) []string {
	if t.old == nil {
		return nil
	}
	return []string{"codex mcp add rewrote the whole [mcp_servers.cutie] table: add again anything you had set there by hand (such as default_tools_approval_mode)."}
}

// codexHome is Codex's own directory: $CODEX_HOME, else ~/.codex.
func codexHome() string {
	if d := os.Getenv("CODEX_HOME"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codex")
}

// codexGet is the cutie entry in home's config.toml, read with codex mcp
// get --json and shaped like the entry setup writes (the transport's
// fields, without its type and empty values); nil when the file or the
// entry is absent. repo marks a repo's .codex, which Codex treats as a
// home of its own here (see withRepoCodexHome). It runs in home, outside
// any project, so a trusted repo's entry never stands in for the user's.
func codexGet(home string, repo bool) (json.RawMessage, error) {
	if !isFile(filepath.Join(home, "config.toml")) {
		return nil, nil
	}
	var out []byte
	get := func() error {
		c := exec.Command("codex", "mcp", "get", serverName, "--json")
		c.Dir = home
		c.Env = append(os.Environ(), "CODEX_HOME="+home)
		var err error
		out, err = c.Output()
		var ee *exec.ExitError
		if errors.As(err, &ee) && strings.Contains(string(ee.Stderr), "No MCP server named") {
			out = nil
			return nil
		}
		if err != nil {
			msg := ""
			if ee != nil {
				msg = ": " + strings.TrimSpace(maskTokens(string(ee.Stderr)))
			}
			return fmt.Errorf("codex mcp get %s (reading %s): %v%s", serverName, filepath.Join(home, "config.toml"), err, msg)
		}
		return nil
	}
	var err error
	if repo {
		err = withRepoCodexHome(home, get)
	} else {
		err = get()
	}
	if err != nil || out == nil {
		return nil, err
	}
	var g struct {
		Transport map[string]any `json:"transport"`
	}
	if err := json.Unmarshal(out, &g); err != nil || g.Transport == nil {
		return nil, fmt.Errorf("codex mcp get %s: unexpected output: %s", serverName, maskTokens(string(out)))
	}
	entry := map[string]any{}
	for k, v := range g.Transport {
		if k == "type" || isEmptyJSON(v) {
			continue
		}
		entry[k] = v
	}
	return json.Marshal(entry)
}

// isEmptyJSON reports whether a decoded JSON value is null, "", [] or {}.
func isEmptyJSON(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	}
	return false
}

// withRepoCodexHome runs fn, which runs codex with CODEX_HOME set to a
// repo's .codex. Codex makes a tmp/ there for itself; one this run made is
// removed, so it never shows up in the repo.
func withRepoCodexHome(home string, fn func() error) error {
	tmp := filepath.Join(home, "tmp")
	_, err := os.Lstat(tmp)
	existed := err == nil
	err = fn()
	if !existed {
		os.RemoveAll(tmp)
	}
	return err
}

// codexEnvNotes says which of this shell's cutie settings won't reach qt
// mcp under Codex, which starts MCP servers with a fixed environment
// (HOME, PATH, USER and a few more) unless the entry sets the rest: the
// board variables, and a config directory other than ~/.config (where qt
// keeps its login).
func codexEnvNotes(env map[string]string) []string {
	var lost []string
	for _, k := range []string{"CUTIE_URL", "CUTIE_TOKEN", "CUTIE_DB"} {
		if _, set := env[k]; os.Getenv(k) != "" && !set {
			lost = append(lost, k)
		}
	}
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		if _, set := env["XDG_CONFIG_HOME"]; !set {
			home, _ := os.UserHomeDir()
			if filepath.Clean(x) != filepath.Join(home, ".config") {
				lost = append(lost, "XDG_CONFIG_HOME")
			}
		}
	}
	if len(lost) == 0 {
		return nil
	}
	return []string{fmt.Sprintf("Codex starts MCP servers with only HOME, PATH and a few basics, so %s from this shell won't reach qt mcp: sign in with qt auth login, or set it with -e in a repo's entry", strings.Join(lost, ", "))}
}
