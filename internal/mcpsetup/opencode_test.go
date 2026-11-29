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
	cfg := filepath.Join(cfgDir, "opencode.json")
	writeFile(t, cfg, `{"mcp":{"servers":{"other":{"type":"remote","url":"https://o"},"quick-ticket":{"type":"remote","url":"https://qt.example/mcp"}}}}`)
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
	for _, s := range []string{"OpenCode (user, " + cfg + "): replaced quick-ticket", "set experimental.mcp_skills: true (loads the board's skills)", `-  "type": "remote"`, "Note: " + filepath.Join(cfgDir, "opencode.jsonc") + " also has a quick-ticket"} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
	// The skills flag is spliced into the same file; other keys stay.
	if b, _ := os.ReadFile(cfg); string(b) != `{"experimental": {"mcp_skills": true},"mcp":{"servers":{"other":{"type":"remote","url":"https://o"},"quick-ticket":{"type":"remote","url":"https://qt.example/mcp"}}}}` {
		t.Errorf("config after setup:\n%s", b)
	}

	os.Remove(log)
	os.Remove(filepath.Join(cfgDir, "opencode.jsonc"))
	before := `{"experimental":{"mcp_skills":true},"mcp":{"servers":{"quick-ticket":{"type":"local","command":["qt","mcp"]}}}}`
	writeFile(t, cfg, before)
	if _, out, err = setup(t, opencodeClient{}, userSpot(dir)); err != nil || !strings.Contains(out, "quick-ticket is already set up") || strings.Contains(out, "mcp_skills") || readLog(t, log) != "" {
		t.Fatalf("set up again: %v %q %q", err, out, readLog(t, log))
	}
	if b, _ := os.ReadFile(cfg); string(b) != before {
		t.Errorf("config changed:\n%s", b)
	}
}

// setup also opts OpenCode into its MCP-skills flag, beside the entry: a
// missing file is started, other experimental keys are kept with the
// file's formatting, an already-true flag changes nothing and says
// nothing, and one explicitly false is the user's choice and stays. A
// value that isn't a boolean refuses rather than guessing.
func TestOpenCodeSkillsFlag(t *testing.T) {
	cfgOf := func(home string) string { return filepath.Join(home, ".config", "opencode", "opencode.json") }

	t.Run("new file", func(t *testing.T) {
		home, dir, log := setupEnv(t)
		_, out, err := setup(t, opencodeClient{}, userSpot(dir))
		if err != nil {
			t.Fatalf("setup: %v\n%s", err, out)
		}
		if !strings.Contains(out, "OpenCode (user, "+cfgOf(home)+"): set experimental.mcp_skills: true (loads the board's skills)") {
			t.Errorf("output lacks the flag line:\n%s", out)
		}
		b, err := os.ReadFile(cfgOf(home))
		if err != nil {
			t.Fatal(err)
		}
		if want := "{\n  \"experimental\": {\n    \"mcp_skills\": true\n  }\n}\n"; string(b) != want {
			t.Errorf("config is %q, want %q", b, want)
		}
		if got, want := readLog(t, log), "opencode ["+dir+"] mcp add --global quick-ticket -- qt mcp\n"; got != want {
			t.Errorf("calls %q, want %q", got, want)
		}
	})

	t.Run("other experimental keys", func(t *testing.T) {
		home, dir, _ := setupEnv(t)
		writeFile(t, cfgOf(home), "{\n  \"$schema\": \"https://opencode.ai/config.json\",\n  \"experimental\": {\n    \"websearch\": true\n  }\n}\n")
		_, _, err := setup(t, opencodeClient{}, userSpot(dir))
		if err != nil {
			t.Fatalf("setup: %v", err)
		}
		b, err := os.ReadFile(cfgOf(home))
		if err != nil {
			t.Fatal(err)
		}
		want := "{\n  \"$schema\": \"https://opencode.ai/config.json\",\n  \"experimental\": {\n    \"mcp_skills\": true,\n    \"websearch\": true\n  }\n}\n"
		if string(b) != want {
			t.Errorf("config is:\n%s\nwant:\n%s", b, want)
		}
	})

	t.Run("already true", func(t *testing.T) {
		home, dir, _ := setupEnv(t)
		before := "{\n  \"experimental\": {\n    \"mcp_skills\": true,\n    \"websearch\": true\n  }\n}\n"
		writeFile(t, cfgOf(home), before)
		_, out, err := setup(t, opencodeClient{}, userSpot(dir))
		if err != nil {
			t.Fatalf("setup: %v\n%s", err, out)
		}
		if strings.Contains(out, "mcp_skills") {
			t.Errorf("already on, but setup talks about it:\n%s", out)
		}
		if b, _ := os.ReadFile(cfgOf(home)); string(b) != before {
			t.Errorf("config changed:\n%s", b)
		}
	})

	t.Run("explicitly false", func(t *testing.T) {
		home, dir, _ := setupEnv(t)
		before := `{"experimental":{"mcp_skills":false},"mcp":{"servers":{}}}`
		writeFile(t, cfgOf(home), before)
		_, out, err := setup(t, opencodeClient{}, userSpot(dir))
		if err != nil {
			t.Fatalf("setup: %v\n%s", err, out)
		}
		if !strings.Contains(out, "experimental.mcp_skills is false in "+cfgOf(home)+": leaving it — the board's skills stay off until you turn it on") {
			t.Errorf("output lacks the leave-it line:\n%s", out)
		}
		if b, _ := os.ReadFile(cfgOf(home)); string(b) != before {
			t.Errorf("config changed:\n%s", b)
		}
	})

	t.Run("not a boolean refuses", func(t *testing.T) {
		home, dir, _ := setupEnv(t)
		writeFile(t, cfgOf(home), `{"experimental":{"mcp_skills":"x"}}`)
		c := opencodeClient{}
		if _, err := c.plan(userSpot(dir)); err == nil || !strings.Contains(err.Error(), "not true or false") {
			t.Fatalf("plan: %v, want a not-true-or-false error", err)
		}
	})
}
