package mcpsetup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// claudeClient is Claude Code, configured through claude mcp.
type claudeClient struct{}

func (claudeClient) name() string  { return "claude" }
func (claudeClient) label() string { return "Claude Code" }

func (c claudeClient) plan(s Spot) (*Target, error) {
	t := &Target{client: c, scope: s.Scope, dir: s.Root}
	var err error
	e := struct {
		Type    string            `json:"type"`
		Command string            `json:"command"`
		Args    []string          `json:"args"`
		Env     map[string]string `json:"env,omitempty"`
	}{"stdio", s.Command[0], s.Command[1:], s.Env}
	t.want, _ = json.Marshal(e)
	projFile := filepath.Join(s.Root, ".mcp.json")
	t.file = claudeConfigFile()
	key := claudeProjectKey(s)
	// Claude Code's precedence is local > project > user.
	localWins := func() {
		if e, _ := readEntry(t.file, "projects", key, "mcpServers", serverName); e != nil {
			t.notes = append(t.notes, fmt.Sprintf("a local-scope quick-ticket wins in this repo (claude mcp remove --scope local %s, run here, drops it)", serverName))
		}
	}
	switch t.scope {
	case "local":
		t.old, err = readEntry(t.file, "projects", key, "mcpServers", serverName)
	case "project":
		localWins()
		t.file = projFile
		t.old, err = readEntry(t.file, "mcpServers", serverName)
	default:
		if t.old, err = readEntry(t.file, "mcpServers", serverName); err != nil {
			break
		}
		localWins()
		if e, _ := readEntry(projFile, "mcpServers", serverName); e != nil {
			t.notes = append(t.notes, fmt.Sprintf("%s has a project quick-ticket, which wins in this repo", projFile))
		}
	}
	return t, err
}

// write sets the entry with claude mcp add-json. It refuses a name that
// exists, so a replace is remove then add, with the old entry put back if
// the add fails: never leave the user without one. The JSON is an
// argument: add-json refuses stdin inside a Claude Code session, where
// agents run this.
func (claudeClient) write(t *Target) error {
	add := func(entry json.RawMessage) error {
		var compact bytes.Buffer
		if err := json.Compact(&compact, entry); err != nil {
			return err
		}
		return runClient(t.dir, "claude", "mcp", "add-json", "--scope", t.scope, serverName, compact.String())
	}
	if t.old != nil {
		if err := runClient(t.dir, "claude", "mcp", "remove", "--scope", t.scope, serverName); err != nil {
			return err
		}
	}
	err := add(t.want)
	if err == nil || t.old == nil {
		return err
	}
	if rerr := add(t.old); rerr != nil {
		var compact bytes.Buffer
		json.Compact(&compact, t.old)
		old := tokenRE.ReplaceAllString(compact.String(), "<your token>")
		old = strings.ReplaceAll(old, "'", `'\''`)
		in := ""
		if t.scope != "user" {
			in = " (in " + t.dir + ")"
		}
		return fmt.Errorf("%w\nputting the old entry back failed too (%v); re-add it%s with:\n  claude mcp add-json --scope %s %s '%s'", err, rerr, in, t.scope, serverName, old)
	}
	return fmt.Errorf("%w (the old entry is back as it was)", err)
}

func (claudeClient) afterWrite(t *Target) []string {
	if t.scope == "user" {
		return nil
	}
	var lines []string
	if t.scope == "project" {
		lines = append(lines, "Claude Code asks once to approve the project servers in .mcp.json: approve quick-ticket when the next session starts.")
	}
	return append(lines, fmt.Sprintf("claude mcp list may warn that quick-ticket is defined in more than one scope: expected, the %s entry wins in this repo.", t.scope))
}

// claudeProjectKey is the directory Claude Code files a local-scope entry
// under: the repo's main checkout, so its worktrees share the entry, else
// the directory itself.
func claudeProjectKey(s Spot) string {
	d := s.WD
	if s.Main != "" {
		d = s.Main
	}
	if real, err := filepath.EvalSymlinks(d); err == nil {
		d = real
	}
	return d
}

// claudeConfigFile is Claude Code's user config: $CLAUDE_CONFIG_DIR/.claude.json,
// else ~/.claude.json.
func claudeConfigFile() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, ".claude.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude.json")
}
