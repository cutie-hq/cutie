package mcpsetup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brendanstennett/quick-ticket/internal/client"
)

// The user entry replaces a pasted-token one through claude mcp (remove,
// then add-json with the JSON as an argument), shows the change with the
// token masked, and never touches the other entry. The old entry's server
// is the one sign-in defaults to.
func TestClaudeUser(t *testing.T) {
	home, dir, log := setupEnv(t)
	cfg := filepath.Join(home, ".claude", ".claude.json")
	writeFile(t, cfg, `{"mcpServers":{"other":{"type":"stdio","command":"other-server"},"quick-ticket":`+pastedEntry+`}}`)

	tg, out, err := setup(t, claudeClient{}, userSpot(dir))
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	if got := PreviousURL([]*Target{tg}); got != "https://qt.example" {
		t.Errorf("PreviousURL = %q", got)
	}
	want := "claude [" + dir + "] mcp remove --scope user quick-ticket\n" +
		"claude [" + dir + "] mcp add-json --scope user quick-ticket\n" +
		"json " + claudeWant() + "\n"
	if got := readLog(t, log); !sameCalls(got, want) {
		t.Fatalf("calls:\n%s\nwant:\n%s", got, want)
	}
	for _, s := range []string{"Claude Code (user, " + cfg + "): replaced quick-ticket", `-  "type": "http"`, `+  "type": "stdio"`, client.MaskToken(pastedToken), "Start a new Claude Code session"} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
	if strings.Contains(out, pastedToken) || strings.Contains(out, "other-server") {
		t.Errorf("output shows the token or another entry:\n%s", out)
	}
}

// A failed add never leaves the user without an entry: the old one goes
// back, and if that fails too qt prints how to re-add it, token masked.
func TestClaudeRestore(t *testing.T) {
	home, dir, log := setupEnv(t)
	writeFile(t, filepath.Join(home, ".claude", ".claude.json"), `{"mcpServers":{"quick-ticket":`+pastedEntry+`}}`)

	t.Setenv("FAKE_FAIL_ADDS", "1")
	_, _, err := setup(t, claudeClient{}, userSpot(dir))
	if err == nil || !strings.Contains(err.Error(), "the old entry is back as it was") || strings.Contains(err.Error(), "qt_failfail") {
		t.Fatalf("add fails: %v", err)
	}
	calls := readLog(t, log)
	if !strings.Contains(calls, "mcp remove --scope user quick-ticket\n") || !strings.HasSuffix(calls, "json "+pastedEntry+"\n") || strings.Count(calls, "add-json") != 2 {
		t.Fatalf("no restore of the old entry:\n%s", calls)
	}

	os.Remove(log)
	os.Remove(log + ".adds")
	t.Setenv("FAKE_FAIL_ADDS", "2")
	_, _, err = setup(t, claudeClient{}, userSpot(dir))
	want := `claude mcp add-json --scope user quick-ticket '{"type":"http","url":"https://qt.example/mcp","headers":{"Authorization":"Bearer <your token>"}}'`
	if err == nil || !strings.Contains(err.Error(), "putting the old entry back failed too") || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), pastedToken) {
		t.Fatalf("restore fails too: %v", err)
	}
}
