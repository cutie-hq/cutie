//go:build !windows

package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// desktopTranscript is a Claude Code transcript as the Claude Desktop
// watcher reads it, under a temp $CLAUDE_CONFIG_DIR, for a worker titled
// "impl-t1: T-1 implement" working in its own worktree dir.
type desktopTranscript struct {
	t    *testing.T
	wt   string
	path string
	env  []string
	dir  string // the served scripts
}

func newDesktopTranscript(t *testing.T) *desktopTranscript {
	t.Helper()
	dir, env, _ := commanderScripts(t, "")
	cfg, wt := t.TempDir(), t.TempDir()
	proj := filepath.Join(cfg, "projects", regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(wt, "-"))
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	d := &desktopTranscript{t: t, wt: wt, path: filepath.Join(proj, "s1.jsonl"), env: append(env, "CLAUDE_CONFIG_DIR="+cfg), dir: dir}
	d.add(map[string]any{"type": "custom-title", "customTitle": "impl-t1: T-1 implement"})
	d.add(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "the brief"}})
	return d
}

// add appends entries, one JSON line each.
func (d *desktopTranscript) add(entries ...map[string]any) {
	d.t.Helper()
	f, err := os.OpenFile(d.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		d.t.Fatal(err)
	}
	defer f.Close()
	for _, e := range entries {
		b, _ := json.Marshal(e)
		if _, err := f.Write(append(b, '\n')); err != nil {
			d.t.Fatal(err)
		}
	}
}

func assistant(stop string, content ...map[string]any) map[string]any {
	return map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": content, "stop_reason": stop}}
}

func toolUse(id, name string, input map[string]any) map[string]any {
	return map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}
}

func toolResult(id, text string) map[string]any {
	return map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": []map[string]any{{"type": "tool_result", "tool_use_id": id, "content": text}}}}
}

func callStarted(id string) map[string]any {
	return map[string]any{"type": "call-started", "toolUseId": id}
}

func reply(text string) map[string]any {
	return assistant("end_turn", map[string]any{"type": "text", "text": text})
}

func (d *desktopTranscript) watch(args ...string) *script {
	d.t.Helper()
	return startScript(d.t, d.env, filepath.Join(d.dir, "backends/claude-desktop-phase-done.sh"),
		append([]string{"impl-t1", "--interval", "1", "--quiet", "2", "--max", "30"}, args...)...)
}

func TestClaudeDesktopWatcher(t *testing.T) {
	t.Run("an ended turn is IDLE, with the reply", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		d.add(reply("Plan:\n1. do the thing"))
		s := d.watch("--worktree", d.wt)
		if line := s.firstLine(t, 15*time.Second); !strings.HasPrefix(line, "IDLE: ") {
			t.Fatalf("first line %q, want IDLE", line)
		}
		if !strings.Contains(s.out.String(), "1. do the thing") {
			t.Fatalf("no reply in:\n%s", s.out.String())
		}
	})
	// A worker started on standby ends its turn with "standby": armed just
	// before its brief lands, the watcher must wait for the brief's turn.
	t.Run("a standby reply is not IDLE", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		d.add(reply("standby"))
		s := d.watch("--worktree", d.wt)
		s.running(t, 5*time.Second)
		d.add(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "the brief"}}, reply("Plan:\n1. sort"))
		if line := s.firstLine(t, 15*time.Second); !strings.HasPrefix(line, "IDLE: ") {
			t.Fatalf("first line %q, want IDLE", line)
		}
	})
	// A tool waiting for approval has no call-started entry yet; one that
	// runs has, and is work, not a gate.
	t.Run("a tool not yet started is BLOCKED; a running one is not", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		d.add(assistant("tool_use", toolUse("u1", "Bash", map[string]any{"command": "make test"})), callStarted("u1"))
		s := d.watch("--worktree", d.wt)
		s.running(t, 4*time.Second)
		d.add(toolResult("u1", "ok"), assistant("tool_use", toolUse("u2", "AskUserQuestion", map[string]any{"questions": "which one?"})))
		if line := s.firstLine(t, 10*time.Second); line != "BLOCKED: impl-t1 is at a gate (AskUserQuestion)" {
			t.Fatalf("first line %q, want BLOCKED at AskUserQuestion", line)
		}
		if !strings.Contains(s.out.String(), "which one?") {
			t.Fatalf("no gate input in:\n%s", s.out.String())
		}
	})
	t.Run("an ended turn with a background job is IDLE-WITH-SHELL", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		d.add(assistant("tool_use", toolUse("u1", "Bash", map[string]any{"command": "make dev"})), callStarted("u1"),
			toolResult("u1", "Command running in background with ID: b1. Output is being written to: x"), reply("server up"))
		s := d.watch("--worktree", d.wt, "--shell-quiet", "3")
		if line := s.firstLine(t, 15*time.Second); !strings.HasPrefix(line, "IDLE-WITH-SHELL: ") {
			t.Fatalf("first line %q, want IDLE-WITH-SHELL", line)
		}
	})
	t.Run("a finished background job is not a shell", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		d.add(assistant("tool_use", toolUse("u1", "Bash", map[string]any{"command": "sleep 1"})), callStarted("u1"),
			toolResult("u1", "Command running in background with ID: b1."),
			map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "<task-notification>\n<task-id>b1</task-id>\n<status>completed</status>\n</task-notification>"}},
			reply("it finished"))
		s := d.watch("--worktree", d.wt, "--shell-quiet", "3")
		if line := s.firstLine(t, 15*time.Second); !strings.HasPrefix(line, "IDLE: ") {
			t.Fatalf("first line %q, want IDLE", line)
		}
	})
	// watch.sh passes a parked worker no worktree: it is found by title.
	t.Run("parked, with no worktree: waits, then RESUMED", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		d.add(reply("waiting for the decision"))
		s := d.watch("--parked")
		s.running(t, 5*time.Second)
		d.add(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "the decision"}})
		if line := s.firstLine(t, 10*time.Second); !strings.HasPrefix(line, "RESUMED") {
			t.Fatalf("first line %q, want RESUMED", line)
		}
	})
	t.Run("parked at a gate, answered with a short turn: RESUMED", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		d.add(assistant("tool_use", toolUse("tu1", "mcp__cutie__add_comment", nil)))
		s := d.watch("--parked")
		s.running(t, 5*time.Second)
		// the whole turn lands between two samples
		d.add(callStarted("tu1"), toolResult("tu1", "ok"), reply("the plan"))
		if line := s.firstLine(t, 10*time.Second); !strings.HasPrefix(line, "RESUMED") {
			t.Fatalf("first line %q, want RESUMED", line)
		}
	})
	t.Run("no transcript titled for the agent is ERROR", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		s := startScript(t, d.env, filepath.Join(d.dir, "backends/claude-desktop-phase-done.sh"), "rev-t1", "--worktree", d.wt, "--interval", "1", "--max", "30")
		if line := s.firstLine(t, 15*time.Second); !strings.HasPrefix(line, "ERROR: no transcript titled rev-t1") {
			t.Fatalf("first line %q, want ERROR", line)
		}
	})
	t.Run("still working is TIMEOUT", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		s := startScript(t, d.env, filepath.Join(d.dir, "backends/claude-desktop-phase-done.sh"), "impl-t1", "--worktree", d.wt, "--interval", "1", "--max", "2")
		if line := s.firstLine(t, 10*time.Second); !strings.HasPrefix(line, "TIMEOUT") {
			t.Fatalf("first line %q, want TIMEOUT", line)
		}
	})
	t.Run("watch.sh --backend claude-desktop", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		d.add(reply("done"))
		s := startScript(t, d.env, filepath.Join(d.dir, "watch.sh"), "--ids", "T-1", "--since", "1", "--backend", "claude-desktop", "--worker", "impl-t1", d.wt, "HEAD", "--max", "60")
		// the watcher's default --quiet is 20 s
		if line := s.firstLine(t, 40*time.Second); !strings.HasPrefix(line, "WORKER impl-t1 IDLE: ") {
			t.Fatalf("got:\n%s", s.out.String())
		}
	})
}
