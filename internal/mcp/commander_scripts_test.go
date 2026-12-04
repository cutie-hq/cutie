//go:build !windows

package mcp

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	embedded "github.com/cutie-hq/cutie/skills"
)

// fakeHerdr answers the two calls the Herdr watcher makes: the agent list
// (one agent, impl-t1, whose status is the content of $FAKE_HERDR_STATUS)
// and a pane read (the content of $FAKE_HERDR_STATUS.screen, else a quiet
// prompt).
const fakeHerdr = `#!/usr/bin/env bash
case "$1 $2" in
  "agent list") printf '{"result":{"agents":[{"name":"impl-t1","agent":"claude","agent_status":"%s"}]}}\n' "$(cat "$FAKE_HERDR_STATUS")" ;;
  "agent read") cat "$FAKE_HERDR_STATUS.screen" 2>/dev/null || echo '> ' ;;
esac
`

// fakeQt stands in for watch.sh's board watch: nothing happens on the board.
const fakeQt = "#!/usr/bin/env bash\nexec sleep 120\n"

// commanderScripts writes the served commander scripts, byte for byte, to a
// temp dir, and the fakes to a bin dir; it returns the scripts dir and an
// environment with the fakes first on PATH.
func commanderScripts(t *testing.T, status string) (dir string, env []string, setStatus func(string)) {
	t.Helper()
	for _, bin := range []string{"bash", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not on PATH", bin)
		}
	}
	dir, bin := t.TempDir(), t.TempDir()
	err := fs.WalkDir(embedded.FS, "commander", func(p string, e fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(p, ".sh") {
			return err
		}
		b, _ := fs.ReadFile(embedded.FS, p)
		out := filepath.Join(dir, strings.TrimPrefix(p, "commander/"))
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		return os.WriteFile(out, b, 0o755)
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"herdr": fakeHerdr, "qt": fakeQt} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	statusFile := filepath.Join(bin, "status")
	setStatus = func(s string) {
		if err := os.WriteFile(statusFile, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	setStatus(status)
	env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "FAKE_HERDR_STATUS="+statusFile)
	return dir, env, setStatus
}

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// script is a running watcher: its output, and a channel closed on exit.
type script struct {
	out  *lockedBuf
	done chan struct{}
}

func startScript(t *testing.T, env []string, path string, args ...string) *script {
	t.Helper()
	cmd := exec.Command("bash", append([]string{path}, args...)...)
	cmd.Env = env
	s := &script{out: &lockedBuf{}, done: make(chan struct{})}
	cmd.Stdout, cmd.Stderr = s.out, s.out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // so cleanup takes its children too
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait(); close(s.done) }()
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); <-s.done })
	return s
}

// running fails the test if the script exits within d.
func (s *script) running(t *testing.T, d time.Duration) {
	t.Helper()
	select {
	case <-s.done:
		t.Fatalf("exited early:\n%s", s.out.String())
	case <-time.After(d):
	}
}

// firstLine waits up to d for the script to exit and returns its first line.
func (s *script) firstLine(t *testing.T, d time.Duration) string {
	t.Helper()
	select {
	case <-s.done:
		line, _, _ := strings.Cut(s.out.String(), "\n")
		return line
	case <-time.After(d):
		t.Fatalf("still running after %s:\n%s", d, s.out.String())
		return ""
	}
}

// Codex's plan menu ("Implement this plan?") leaves the agent `done`, not
// `blocked`: the watcher must find it on screen and report a gate, not a
// finished stage.
func TestHerdrCodexPlanMenu(t *testing.T) {
	dir, env, _ := commanderScripts(t, "done")
	for _, e := range env {
		if f, ok := strings.CutPrefix(e, "FAKE_HERDR_STATUS="); ok {
			menu := "• Proposed Plan\n  # Add a blank line\n  Implement this plan?\n› 1. Yes, implement this plan          Switch to Default and start coding\n  2. Yes, clear context and implement  Start a fresh thread\n  3. No, stay in Plan mode             Continue planning with the model\n  enter select · esc back\n"
			if err := os.WriteFile(f+".screen", []byte(menu), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	s := startScript(t, env, filepath.Join(dir, "backends/herdr-phase-done.sh"), "impl-t1", "--interval", "1", "--quiet", "2", "--max", "30")
	if line := s.firstLine(t, 15*time.Second); !strings.HasPrefix(line, "BLOCKED") {
		t.Fatalf("first line %q, want BLOCKED", line)
	}
}

// A parked worker waits on the human: at rest it must not read as FINISHED,
// and the watcher reports RESUMED only once a message makes it work again.
func TestHerdrParkedWatch(t *testing.T) {
	t.Run("idle, not parked: finished", func(t *testing.T) {
		t.Parallel()
		dir, env, _ := commanderScripts(t, "idle")
		s := startScript(t, env, filepath.Join(dir, "backends/herdr-phase-done.sh"), "impl-t1", "--interval", "1", "--quiet", "2", "--max", "30")
		if line := s.firstLine(t, 15*time.Second); !strings.HasPrefix(line, "FINISHED") {
			t.Fatalf("first line %q, want FINISHED", line)
		}
	})
	t.Run("idle, parked: waits, then resumed", func(t *testing.T) {
		t.Parallel()
		dir, env, set := commanderScripts(t, "idle")
		s := startScript(t, env, filepath.Join(dir, "backends/herdr-phase-done.sh"), "impl-t1", "--parked", "--interval", "1", "--quiet", "2", "--max", "60")
		s.running(t, 6*time.Second)
		set("working")
		if line := s.firstLine(t, 10*time.Second); !strings.HasPrefix(line, "RESUMED") {
			t.Fatalf("first line %q, want RESUMED", line)
		}
	})
	// Re-armed while still answering a liaison's question: it must come to
	// rest before working again counts.
	t.Run("parked while working: rest first", func(t *testing.T) {
		t.Parallel()
		dir, env, set := commanderScripts(t, "working")
		s := startScript(t, env, filepath.Join(dir, "backends/herdr-phase-done.sh"), "impl-t1", "--parked", "--interval", "1", "--max", "60")
		s.running(t, 5*time.Second)
		set("idle")
		s.running(t, 3*time.Second)
		set("working")
		if line := s.firstLine(t, 10*time.Second); !strings.HasPrefix(line, "RESUMED") {
			t.Fatalf("first line %q, want RESUMED", line)
		}
	})
	t.Run("watch.sh --parked", func(t *testing.T) {
		t.Parallel()
		dir, env, set := commanderScripts(t, "idle")
		s := startScript(t, env, filepath.Join(dir, "watch.sh"), "--ids", "T-1", "--since", "1", "--backend", "herdr", "--parked", "impl-t1", "--max", "60")
		s.running(t, 3*time.Second)
		set("working")
		if line := s.firstLine(t, 20*time.Second); !strings.HasPrefix(line, "WORKER impl-t1 RESUMED") {
			t.Fatalf("first line %q, want WORKER impl-t1 RESUMED", line)
		}
	})
}
