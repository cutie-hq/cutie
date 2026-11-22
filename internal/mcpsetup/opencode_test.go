package mcpsetup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// OpenCode's user entry goes through opencode mcp add --global; setup reads
// its config (JSONC too) to show the change, says when nothing changes,
// and names a same-named entry that wins elsewhere.
func TestOpenCodeUser(t *testing.T) {
	home, dir, log := setupEnv(t)
	cfgDir := filepath.Join(home, ".config", "opencode")
	writeFile(t, filepath.Join(cfgDir, "opencode.json"), `{"mcp":{"servers":{"other":{"type":"remote","url":"https://o"},"quick-ticket":{"type":"remote","url":"https://qt.example/mcp"}}}}`)
	writeFile(t, filepath.Join(cfgDir, "opencode.jsonc"), `{
  // the comment says "quick-ticket": not a key
  "mcp": {"servers": {"quick-ticket": {"type": "local", "command": ["old"],},},}, /* trailing */
}`)

	_, out, err := setup(t, opencodeClient{}, userSpot(dir))
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	if got, want := readLog(t, log), "opencode ["+dir+"] mcp add --global quick-ticket -- qt mcp\n"; got != want {
		t.Fatalf("calls %q, want %q", got, want)
	}
	for _, s := range []string{"OpenCode (user, " + filepath.Join(cfgDir, "opencode.json") + "): replaced quick-ticket", `-  "type": "remote"`, "Note: " + filepath.Join(cfgDir, "opencode.jsonc") + " also has a quick-ticket"} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}

	os.Remove(log)
	os.Remove(filepath.Join(cfgDir, "opencode.jsonc"))
	writeFile(t, filepath.Join(cfgDir, "opencode.json"), `{"mcp":{"servers":{"quick-ticket":{"type":"local","command":["qt","mcp"]}}}}`)
	if _, out, err = setup(t, opencodeClient{}, userSpot(dir)); err != nil || !strings.Contains(out, "quick-ticket is already set up") || readLog(t, log) != "" {
		t.Fatalf("set up again: %v %q %q", err, out, readLog(t, log))
	}
}
