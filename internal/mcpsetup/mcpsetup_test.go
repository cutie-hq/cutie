package mcpsetup

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/cutie-hq/cutie/internal/mcpsetup/mcpsetuptest"
)

// The fake-client harness is mcpsetuptest's, shared with cmd/qt's tests.
var (
	writeFile = mcpsetuptest.WriteFile
	readLog   = mcpsetuptest.ReadLog
	sameCalls = mcpsetuptest.SameCalls
)

const (
	pastedToken = mcpsetuptest.PastedToken
	pastedEntry = mcpsetuptest.PastedEntry
)

// setupEnv sandboxes the clients' configs with fake clients on PATH (see
// mcpsetuptest.Sandbox) and works in a new directory. The shell's board
// variables are cleared: Codex's setup notes them.
func setupEnv(t *testing.T) (home, dir, log string) {
	t.Helper()
	for _, k := range []string{"CUTIE_URL", "CUTIE_TOKEN", "CUTIE_DB"} {
		t.Setenv(k, "")
	}
	home, log = mcpsetuptest.Sandbox(t)
	dir = t.TempDir()
	t.Chdir(dir)
	return home, dir, log
}

// userSpot is what qt mcp setup plans from for the user entry, run at the
// top of a main checkout with no --as or -e.
func userSpot(dir string) Spot {
	return Spot{Scope: "user", Root: dir, WD: dir, Main: dir, Command: []string{"qt", "mcp"}}
}

// projectSpot is what qt mcp setup --scope project plans from, in the same
// place.
func projectSpot(dir string) Spot {
	return Spot{Scope: "project", Root: dir, WD: dir, Main: dir, Command: []string{"qt", "mcp"}}
}

// setup plans c's target for s and applies it, as one qt mcp setup run
// does for that client.
func setup(t *testing.T, c adapter, s Spot) (*Target, string, error) {
	t.Helper()
	tg, err := c.plan(s)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	var out bytes.Buffer
	err = tg.Apply(&out, false)
	return tg, out.String(), err
}

// claudeWant is the entry setup gives Claude Code for qt mcp args.
func claudeWant(args ...string) string {
	b, _ := json.Marshal(map[string]any{"type": "stdio", "command": "qt", "args": append([]string{"mcp"}, args...)})
	return string(b)
}
