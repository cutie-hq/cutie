package mcpsetup

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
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
if [ -n "$FAKE_FAIL_ADDS" ] && [ "$n" -le "$FAKE_FAIL_ADDS" ]; then echo "add failed for qt_failfailfailfail9999" >&2; exit 1; fi
`

const pastedToken = "qt_pastedpastedpasted1234"

const pastedEntry = `{"type":"http","url":"https://qt.example/mcp","headers":{"Authorization":"Bearer ` + pastedToken + `"}}`

// setupEnv sandboxes HOME and every client config dir, puts the fake
// clients first on PATH, and works in a new directory.
func setupEnv(t *testing.T) (home, dir, log string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	bin := t.TempDir()
	for _, n := range []string{"claude", "opencode"} {
		if err := os.WriteFile(filepath.Join(bin, n), []byte(fakeClient), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	log = filepath.Join(t.TempDir(), "log")
	t.Setenv("FAKE_LOG", log)
	t.Setenv("FAKE_FAIL_ADDS", "")
	dir = t.TempDir()
	t.Chdir(dir)
	return home, dir, log
}

// userSpot is what qt mcp setup plans from for the user entry, run at the
// top of a main checkout with no --as or -e.
func userSpot(dir string) Spot {
	return Spot{Scope: "user", Root: dir, WD: dir, Main: dir, Command: []string{"qt", "mcp"}}
}

// setup plans c's target for s and applies it, as one qt mcp setup run
// does for that client.
func setup(t *testing.T, c Client, s Spot) (*Target, string, error) {
	t.Helper()
	tg, err := Plan(c, s)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	var out bytes.Buffer
	err = tg.Apply(&out, false)
	return tg, out.String(), err
}

func writeFile(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readLog(t *testing.T, log string) string {
	t.Helper()
	b, err := os.ReadFile(log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// claudeWant is the entry setup gives Claude Code for qt mcp args.
func claudeWant(args ...string) string {
	b, _ := json.Marshal(map[string]any{"type": "stdio", "command": "qt", "args": append([]string{"mcp"}, args...)})
	return string(b)
}

// sameCalls compares two logs whose add-json JSON may order keys
// differently.
func sameCalls(a, b string) bool {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	if len(al) != len(bl) {
		return false
	}
	for i := range al {
		x, y := al[i], bl[i]
		if strings.HasPrefix(x, "json ") && strings.HasPrefix(y, "json ") {
			if !sameJSON(json.RawMessage(x[5:]), json.RawMessage(y[5:])) {
				return false
			}
		} else if x != y {
			return false
		}
	}
	return true
}
