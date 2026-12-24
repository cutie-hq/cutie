// Package mcpsetuptest fakes the MCP clients qt mcp setup drives, for the
// tests of internal/mcpsetup and of the command in cmd/qt.
package mcpsetuptest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// fakeClient stands in for claude and opencode: it logs each call (its
// name, working directory and args, with add-json's JSON on a line of its
// own) and fails the first $FAKE_FAIL_ADDS add-json calls. Like Claude Code
// inside a session, it refuses add-json's JSON on stdin.
const fakeClient = `#!/bin/sh
if [ "$2" != "add-json" ]; then
  printf '%s [%s] %s\n' "$(basename "$0")" "$PWD" "$*" >> "$FAKE_LOG"
  exit 0
fi
printf '%s [%s] %s %s %s %s %s\njson %s\n' "$(basename "$0")" "$PWD" "$1" "$2" "$3" "$4" "$5" "$6" >> "$FAKE_LOG"
if [ "$6" = "-" ]; then echo "Reading the JSON from stdin is refused inside a Claude Code session" >&2; exit 1; fi
n=$(cat "$FAKE_LOG.adds" 2>/dev/null || echo 0); n=$((n+1)); echo $n > "$FAKE_LOG.adds"
if [ -n "$FAKE_FAIL_ADDS" ] && [ "$n" -le "$FAKE_FAIL_ADDS" ]; then echo "add failed for cutie_failfailfailfail9999" >&2; exit 1; fi
`

// fakeCodex stands in for codex: it logs each call with its working
// directory and CODEX_HOME, makes $CODEX_HOME/tmp as the real one does,
// and answers mcp get with $CODEX_HOME/fake-get.json (what codex mcp get
// --json prints), or the real one's error when that file is absent.
const fakeCodex = `#!/bin/sh
printf 'codex [%s] {%s} %s\n' "$PWD" "$CODEX_HOME" "$*" >> "$FAKE_LOG"
mkdir -p "$CODEX_HOME/tmp"
if [ "$2" = get ]; then
  if [ -f "$CODEX_HOME/fake-get.json" ]; then cat "$CODEX_HOME/fake-get.json"; exit 0; fi
  echo "Error: No MCP server named '$3' found." >&2; exit 1
fi
`

// PastedToken is the token in PastedEntry.
const PastedToken = "cutie_pastedpastedpasted1234"

// PastedEntry is a cutie entry from before qt mcp setup: the
// server's URL with a pasted token.
const PastedEntry = `{"type":"http","url":"https://cutie.example/mcp","headers":{"Authorization":"Bearer ` + PastedToken + `"}}`

// Sandbox sandboxes HOME and every client config dir and puts the fake
// clients first on PATH. log is the file they log their calls to.
func Sandbox(t *testing.T) (home, log string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake clients are #!/bin/sh scripts, which Windows can't run, and HOME doesn't move a Windows user's home (T-255)")
	}
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	bin := t.TempDir()
	for n, script := range map[string]string{"claude": fakeClient, "opencode": fakeClient, "codex": fakeCodex} {
		if err := os.WriteFile(filepath.Join(bin, n), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	log = filepath.Join(t.TempDir(), "log")
	t.Setenv("FAKE_LOG", log)
	t.Setenv("FAKE_FAIL_ADDS", "")
	return home, log
}

// WriteFile writes s to path, making its directory.
func WriteFile(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

// ReadLog is the fake clients' calls so far; "" when none ran.
func ReadLog(t *testing.T, log string) string {
	t.Helper()
	b, err := os.ReadFile(log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// SameCalls compares two logs whose add-json JSON may order keys
// differently.
func SameCalls(a, b string) bool {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	if len(al) != len(bl) {
		return false
	}
	for i := range al {
		x, y := al[i], bl[i]
		if strings.HasPrefix(x, "json ") && strings.HasPrefix(y, "json ") {
			if !jsonEqual(x[5:], y[5:]) {
				return false
			}
		} else if x != y {
			return false
		}
	}
	return true
}

// jsonEqual reports whether a and b are the same JSON value.
func jsonEqual(a, b string) bool {
	var x, y any
	return json.Unmarshal([]byte(a), &x) == nil && json.Unmarshal([]byte(b), &y) == nil && reflect.DeepEqual(x, y)
}
