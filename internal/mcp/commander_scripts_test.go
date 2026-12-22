//go:build !windows

package mcp

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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

// fakeQt stands in for watch.sh's board watch. It records its arguments in
// $FAKE_QT_EVENT.args, then waits for $FAKE_QT_EVENT to appear (until then,
// nothing happens on the board), prints it and exits with the code in
// $FAKE_QT_EVENT.rc (default 0).
const fakeQt = `#!/usr/bin/env bash
printf '%s\n' "$*" >"$FAKE_QT_EVENT.args"
while [ ! -f "$FAKE_QT_EVENT" ]; do sleep 0.2; done
cat "$FAKE_QT_EVENT"
exit "$(cat "$FAKE_QT_EVENT.rc" 2>/dev/null || echo 0)"
`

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
	env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "FAKE_HERDR_STATUS="+statusFile,
		"FAKE_QT_EVENT="+filepath.Join(bin, "event"))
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
// worker at rest.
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

// Current Claude Code lists a worker's own background jobs as "N background
// tasks": a worker waiting on them is busy, not at rest, so the watcher
// reports IDLE-WITH-SHELL once --shell-quiet passes, never IDLE.
func TestHerdrBackgroundTasks(t *testing.T) {
	dir, env, _ := commanderScripts(t, "idle")
	for _, e := range env {
		if f, ok := strings.CutPrefix(e, "FAKE_HERDR_STATUS="); ok {
			screen := "● I'll pick up when it reports.\n\n> \n  ⏵⏵ auto mode on · 3 background tasks · ↓ to manage\n"
			if err := os.WriteFile(f+".screen", []byte(screen), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	s := startScript(t, env, filepath.Join(dir, "backends/herdr-phase-done.sh"), "impl-t1", "--interval", "1", "--quiet", "2", "--shell-quiet", "6", "--max", "30")
	s.running(t, 5*time.Second)
	if line := s.firstLine(t, 10*time.Second); !strings.HasPrefix(line, "IDLE-WITH-SHELL: ") {
		t.Fatalf("first line %q, want IDLE-WITH-SHELL", line)
	}
}

// A parked worker waits on the human: at rest it must not read as IDLE,
// and the watcher reports RESUMED only once a message makes it work again.
func TestHerdrParkedWatch(t *testing.T) {
	t.Run("idle, not parked: at rest", func(t *testing.T) {
		t.Parallel()
		dir, env, _ := commanderScripts(t, "idle")
		s := startScript(t, env, filepath.Join(dir, "backends/herdr-phase-done.sh"), "impl-t1", "--interval", "1", "--quiet", "2", "--max", "30")
		if line := s.firstLine(t, 15*time.Second); !strings.HasPrefix(line, "IDLE: ") {
			t.Fatalf("first line %q, want IDLE", line)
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

// boardEvent makes the fake board watch print out and exit with rc.
func boardEvent(t *testing.T, env []string, out string, rc int) {
	t.Helper()
	for _, e := range env {
		if f, ok := strings.CutPrefix(e, "FAKE_QT_EVENT="); ok {
			if err := os.WriteFile(f+".rc", []byte(strconv.Itoa(rc)), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f, []byte(out), 0o644); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatal("no FAKE_QT_EVENT in env")
}

// recorded returns the lines the fakes wrote to $FAKE_QT_EVENT<suffix>, once
// there are n: ".args" holds the board watch's arguments, ".workers" each
// fake backend watcher's.
func recorded(t *testing.T, env []string, suffix string, n int) []string {
	t.Helper()
	for _, e := range env {
		if f, ok := strings.CutPrefix(e, "FAKE_QT_EVENT="); ok {
			for range 50 {
				if b, err := os.ReadFile(f + suffix); err == nil {
					if s := strings.TrimSpace(string(b)); s != "" {
						if lines := strings.Split(s, "\n"); len(lines) >= n {
							return lines
						}
					}
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
	}
	t.Fatalf("fewer than %d lines in $FAKE_QT_EVENT%s", n, suffix)
	return nil
}

// boardArgs returns the arguments watch.sh gave the board watch, once it
// has started.
func boardArgs(t *testing.T, env []string) string {
	t.Helper()
	return recorded(t, env, ".args", 1)[0]
}

// By default watch.sh keeps a 45-minute clock only while a --worker works.
// With nothing working (no worker, or only --parked: a wait on the human) it
// has none, so it wakes the commander only on an event, never with a quiet
// TIMEOUT, and every event still wakes it.
func TestWatchNoClock(t *testing.T) {
	watch := func(t *testing.T, status string, args ...string) (*script, []string, func(string)) {
		dir, env, set := commanderScripts(t, status)
		s := startScript(t, env, filepath.Join(dir, "watch.sh"), append([]string{"--ids", "T-1", "--since", "7"}, args...)...)
		return s, env, set
	}
	// fakeWatch runs watch.sh with a backend whose watcher records its
	// arguments and never exits, and returns the board's and the watchers'.
	fakeWatch := func(t *testing.T, nWorkers int, args ...string) (board string, workers []string) {
		dir, env, _ := commanderScripts(t, "working")
		fake := "#!/usr/bin/env bash\nprintf '%s\\n' \"$*\" >>\"$FAKE_QT_EVENT.workers\"\nexec sleep 120\n"
		if err := os.WriteFile(filepath.Join(dir, "backends/fake-phase-done.sh"), []byte(fake), 0o755); err != nil {
			t.Fatal(err)
		}
		s := startScript(t, env, filepath.Join(dir, "watch.sh"), append([]string{"--ids", "T-1", "--since", "7", "--backend", "fake"}, args...)...)
		board = boardArgs(t, env)
		if nWorkers > 0 {
			workers = recorded(t, env, ".workers", nWorkers)
		}
		s.running(t, 2*time.Second)
		return board, workers
	}
	// A worker working keeps the 45-minute clock (checked by its arguments,
	// not by waiting); the watchers outlive it so the clock decides.
	t.Run("a working worker gets the 45-minute clock", func(t *testing.T) {
		t.Parallel()
		board, workers := fakeWatch(t, 2, "--worker", "impl-t1", t.TempDir(), "HEAD", "--parked", "hitl-t2")
		if !strings.Contains(board, "--hold --once --timeout 2760s --since 7") {
			t.Fatalf("board watch args %q, want --timeout 2760s", board)
		}
		for _, got := range workers {
			if !strings.HasSuffix(got, "--max 2820") {
				t.Fatalf("backend watcher args %q, want --max 2820", got)
			}
		}
	})
	t.Run("nothing working: no clock", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			name     string
			nWorkers int
			args     []string
		}{
			{"no worker", 0, nil},
			{"only --parked", 1, []string{"--parked", "hitl-t2"}},
			{"only --gated", 1, []string{"--gated", "impl-t1", t.TempDir(), "HEAD", "toolu_1"}},
			{"--max 0 wins over a worker", 1, []string{"--worker", "impl-t1", t.TempDir(), "HEAD", "--max", "0"}},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				board, workers := fakeWatch(t, c.nWorkers, c.args...)
				if !strings.Contains(board, "--hold --once --timeout 0s --since 7") {
					t.Fatalf("board watch args %q, want --timeout 0s (none)", board)
				}
				for _, got := range workers {
					if !strings.HasSuffix(got, "--max 0") {
						t.Fatalf("backend watcher args %q, want --max 0 (none)", got)
					}
				}
			})
		}
	})
	t.Run("a comment wakes it", func(t *testing.T) {
		t.Parallel()
		s, env, _ := watch(t, "idle")
		s.running(t, 2*time.Second)
		boardEvent(t, env, "16:45:39 T-1 alice commented: hi\n(next: --since 9)\n", 0)
		if line := s.firstLine(t, 10*time.Second); line != "COMMENT 16:45:39 T-1 alice commented: hi" || !strings.Contains(s.out.String(), "next: --since 9") {
			t.Fatalf("got:\n%s", s.out.String())
		}
	})
	// An outcome comment (anyone's: the board watch asks for comment.outcome)
	// is a stage's result, told apart from an outside comment (T-224).
	t.Run("an outcome comment wakes it", func(t *testing.T) {
		t.Parallel()
		s, env, _ := watch(t, "idle", "--exclude-actor", "me")
		if got := boardArgs(t, env); !strings.Contains(got, "--types comment.added,comment.outcome --exclude-actor me --hold") {
			t.Fatalf("board watch args %q, want comment.outcome", got)
		}
		s.running(t, 2*time.Second)
		boardEvent(t, env, "16:45:39 T-1 brendan outcome passed: built, 3 commits\n(next: --since 9)\n", 0)
		if line := s.firstLine(t, 10*time.Second); line != "OUTCOME 16:45:39 T-1 brendan outcome passed: built, 3 commits" || !strings.Contains(s.out.String(), "next: --since 9") {
			t.Fatalf("got:\n%s", s.out.String())
		}
	})
	// A lease that lapsed while the machine slept fails qt watch --hold's
	// next renewal, which exits 3.
	t.Run("a lost lease wakes it", func(t *testing.T) {
		t.Parallel()
		s, env, _ := watch(t, "idle")
		s.running(t, 2*time.Second)
		boardEvent(t, env, "T-1 lease lost: no active lease\n(next: --since 8)\n", 3)
		if line := s.firstLine(t, 10*time.Second); line != "LEASE-LOST T-1: no active lease" {
			t.Fatalf("got:\n%s", s.out.String())
		}
	})
	t.Run("a worker at rest wakes it", func(t *testing.T) {
		t.Parallel()
		s, _, set := watch(t, "working", "--backend", "herdr", "--worker", "impl-t1", t.TempDir(), "HEAD")
		s.running(t, 2*time.Second)
		set("idle")
		// the Herdr watcher's --quiet is 20 s at rest
		if line := s.firstLine(t, 40*time.Second); !strings.HasPrefix(line, "WORKER impl-t1 IDLE: ") {
			t.Fatalf("got:\n%s", s.out.String())
		}
	})
	t.Run("--max still times out", func(t *testing.T) {
		t.Parallel()
		s, env, _ := watch(t, "idle", "--max", "2")
		if got := boardArgs(t, env); !strings.Contains(got, "--timeout 62s") {
			t.Fatalf("board watch args %q, want --timeout 62s", got)
		}
		if line := s.firstLine(t, 10*time.Second); line != "TIMEOUT: nothing for 2s" {
			t.Fatalf("got:\n%s", s.out.String())
		}
	})
	t.Run("herdr watcher: --max 0 is no clock", func(t *testing.T) {
		t.Parallel()
		dir, env, _ := commanderScripts(t, "working")
		timed := startScript(t, env, filepath.Join(dir, "backends/herdr-phase-done.sh"), "impl-t1", "--interval", "1", "--max", "1")
		none := startScript(t, env, filepath.Join(dir, "backends/herdr-phase-done.sh"), "impl-t1", "--interval", "1", "--max", "0")
		if line := timed.firstLine(t, 10*time.Second); !strings.HasPrefix(line, "TIMEOUT") {
			t.Fatalf("--max 1: first line %q, want TIMEOUT", line)
		}
		none.running(t, 3*time.Second)
	})
}
