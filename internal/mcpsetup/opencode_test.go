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
	for _, s := range []string{"OpenCode (user, " + cfg + "): replaced quick-ticket", `-  "type": "remote"`, "Note: " + filepath.Join(cfgDir, "opencode.jsonc") + " also has a quick-ticket"} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
	// The user's global config is never edited: no flag write, no word
	// about it (T-141 revision).
	if strings.Contains(out, "mcp_skills") {
		t.Errorf("user-scope setup mentions the skills flag:\n%s", out)
	}
	if b, _ := os.ReadFile(cfg); string(b) != `{"mcp":{"servers":{"other":{"type":"remote","url":"https://o"},"quick-ticket":{"type":"remote","url":"https://qt.example/mcp"}}}}` {
		t.Errorf("config after setup:\n%s", b)
	}

	os.Remove(log)
	os.Remove(filepath.Join(cfgDir, "opencode.jsonc"))
	// A flag the user set themselves stays: set up again, nothing said.
	before := `{"experimental":{"mcp_skills":true},"mcp":{"servers":{"quick-ticket":{"type":"local","command":["qt","mcp"]}}}}`
	writeFile(t, cfg, before)
	if _, out, err = setup(t, opencodeClient{}, userSpot(dir)); err != nil || !strings.Contains(out, "quick-ticket is already set up") || strings.Contains(out, "mcp_skills") || readLog(t, log) != "" {
		t.Fatalf("set up again: %v %q %q", err, out, readLog(t, log))
	}
	if b, _ := os.ReadFile(cfg); string(b) != before {
		t.Errorf("config changed:\n%s", b)
	}
}

// setup also opts OpenCode into its MCP-skills flag beside the repo's
// entry (a user's global config is never edited — T-141 revision): a
// missing file is started, other experimental keys are kept with the
// file's formatting, an already-true flag changes nothing and says
// nothing, and one explicitly false is the user's choice and stays. A
// value that isn't a boolean refuses rather than guessing. At user scope
// there is no flag at all: nothing written, nothing said.
func TestOpenCodeSkillsFlag(t *testing.T) {
	repoCfg := func(dir string) string { return filepath.Join(dir, "opencode.json") }

	t.Run("new file", func(t *testing.T) {
		_, dir, log := setupEnv(t)
		_, out, err := setup(t, opencodeClient{}, projectSpot(dir))
		if err != nil {
			t.Fatalf("setup: %v\n%s", err, out)
		}
		if !strings.Contains(out, "OpenCode (project, "+repoCfg(dir)+"): set experimental.mcp_skills: true (loads the board's skills)") {
			t.Errorf("output lacks the flag line:\n%s", out)
		}
		b, err := os.ReadFile(repoCfg(dir))
		if err != nil {
			t.Fatal(err)
		}
		if want := "{\n  \"experimental\": {\n    \"mcp_skills\": true\n  }\n}\n"; string(b) != want {
			t.Errorf("config is %q, want %q", b, want)
		}
		if got, want := readLog(t, log), "opencode ["+dir+"] mcp add quick-ticket -- qt mcp\n"; got != want {
			t.Errorf("calls %q, want %q", got, want)
		}
	})

	t.Run("other experimental keys", func(t *testing.T) {
		_, dir, _ := setupEnv(t)
		writeFile(t, repoCfg(dir), "{\n  \"$schema\": \"https://opencode.ai/config.json\",\n  \"experimental\": {\n    \"websearch\": true\n  }\n}\n")
		_, _, err := setup(t, opencodeClient{}, projectSpot(dir))
		if err != nil {
			t.Fatalf("setup: %v", err)
		}
		b, err := os.ReadFile(repoCfg(dir))
		if err != nil {
			t.Fatal(err)
		}
		want := "{\n  \"$schema\": \"https://opencode.ai/config.json\",\n  \"experimental\": {\n    \"mcp_skills\": true,\n    \"websearch\": true\n  }\n}\n"
		if string(b) != want {
			t.Errorf("config is:\n%s\nwant:\n%s", b, want)
		}
	})

	t.Run("already true", func(t *testing.T) {
		_, dir, _ := setupEnv(t)
		before := "{\n  \"experimental\": {\n    \"mcp_skills\": true,\n    \"websearch\": true\n  }\n}\n"
		writeFile(t, repoCfg(dir), before)
		_, out, err := setup(t, opencodeClient{}, projectSpot(dir))
		if err != nil {
			t.Fatalf("setup: %v\n%s", err, out)
		}
		if strings.Contains(out, "mcp_skills") {
			t.Errorf("already on, but setup talks about it:\n%s", out)
		}
		if b, _ := os.ReadFile(repoCfg(dir)); string(b) != before {
			t.Errorf("config changed:\n%s", b)
		}
	})

	t.Run("explicitly false", func(t *testing.T) {
		_, dir, _ := setupEnv(t)
		before := `{"experimental":{"mcp_skills":false},"mcp":{"servers":{}}}`
		writeFile(t, repoCfg(dir), before)
		_, out, err := setup(t, opencodeClient{}, projectSpot(dir))
		if err != nil {
			t.Fatalf("setup: %v\n%s", err, out)
		}
		if !strings.Contains(out, "experimental.mcp_skills is false in "+repoCfg(dir)+": leaving it — the board's skills stay off until you turn it on") {
			t.Errorf("output lacks the leave-it line:\n%s", out)
		}
		if b, _ := os.ReadFile(repoCfg(dir)); string(b) != before {
			t.Errorf("config changed:\n%s", b)
		}
	})

	t.Run("not a boolean refuses", func(t *testing.T) {
		_, dir, _ := setupEnv(t)
		writeFile(t, repoCfg(dir), `{"experimental":{"mcp_skills":"x"}}`)
		c := opencodeClient{}
		if _, err := c.plan(projectSpot(dir)); err == nil || !strings.Contains(err.Error(), "not true or false") {
			t.Fatalf("plan: %v, want a not-true-or-false error", err)
		}
	})

	t.Run("user scope never touches it", func(t *testing.T) {
		home, dir, _ := setupEnv(t)
		cfg := filepath.Join(home, ".config", "opencode", "opencode.json")
		// Even an explicit false — the user's choice — is left alone
		// and unspoken: at user scope there is no flag write, read or
		// output at all.
		before := `{"experimental":{"mcp_skills":false},"theme":"dark"}`
		writeFile(t, cfg, before)
		_, out, err := setup(t, opencodeClient{}, userSpot(dir))
		if err != nil {
			t.Fatalf("setup: %v\n%s", err, out)
		}
		if strings.Contains(out, "mcp_skills") {
			t.Errorf("user-scope setup mentions the skills flag:\n%s", out)
		}
		if b, _ := os.ReadFile(cfg); string(b) != before {
			t.Errorf("user config changed:\n%s", b)
		}
	})
}
