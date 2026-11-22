package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
