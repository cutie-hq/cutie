//go:build !windows

package mcp

import (
	"encoding/json"
	"os"
	"os/exec"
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

// projectSlug is Claude Code's directory name for a project path.
func projectSlug(path string) string {
	return regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(path, "-")
}

func newDesktopTranscript(t *testing.T) *desktopTranscript {
	t.Helper()
	dir, env, _ := commanderScripts(t, "")
	cfg, wt := t.TempDir(), t.TempDir()
	proj := filepath.Join(cfg, "projects", projectSlug(wt))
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
	for _, e := range entries {
		b, _ := json.Marshal(e)
		d.write(append(b, '\n'))
	}
}

func (d *desktopTranscript) write(b []byte) {
	d.t.Helper()
	f, err := os.OpenFile(d.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		d.t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(b); err != nil {
		d.t.Fatal(err)
	}
}

func assistant(stop string, content ...map[string]any) map[string]any {
	return map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": content, "stop_reason": stop}}
}

// message is an assistant entry of the API message id, calling tools.
func message(id string, content ...map[string]any) map[string]any {
	e := assistant("tool_use", content...)
	e["message"].(map[string]any)["id"] = id
	return e
}

func toolUse(id, name string, input map[string]any) map[string]any {
	return map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}
}

func userText(s string) map[string]any {
	return map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": s}}
}

// peerText is a message another session sent, as commander's briefs and
// relayed answers arrive.
func peerText(s string) map[string]any {
	e := userText("Another Claude session sent a message: " + s)
	e["isMeta"], e["origin"] = true, map[string]any{"kind": "peer"}
	return e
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
	t.Run("a brief from commander starts a turn: the old reply is not IDLE", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		d.add(reply("the approved plan"), peerText("build it"))
		s := d.watch("--worktree", d.wt)
		s.running(t, 5*time.Second)
		d.add(reply("built"))
		if line := s.firstLine(t, 15*time.Second); !strings.HasPrefix(line, "IDLE: ") || !strings.HasSuffix(strings.TrimSpace(s.out.String()), "built") {
			t.Fatalf("got:\n%s", s.out.String())
		}
	})
	t.Run("briefed, then interrupted before any reply, is IDLE", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		d.add(reply("standby"), peerText("the brief"), callStarted("u1"), assistant("tool_use", toolUse("u1", "Bash", nil)),
			toolResult("u1", "ok"), userText("[Request interrupted by user]"))
		s := d.watch("--worktree", d.wt)
		if line := s.firstLine(t, 15*time.Second); !strings.HasPrefix(line, "IDLE: ") {
			t.Fatalf("first line %q, want IDLE", line)
		}
	})
	// A line can be read half written; call-started usually comes first.
	t.Run("a half-written line is read once whole", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		d.add(callStarted("u1"), assistant("tool_use", toolUse("u1", "Bash", nil)))
		s := d.watch("--worktree", d.wt, "--gate", "2")
		s.running(t, 4*time.Second)
		d.add(toolResult("u1", "ok"))
		b, _ := json.Marshal(reply("the plan"))
		d.write(b[:len(b)/2])
		s.running(t, 3*time.Second)
		d.write(append(b[len(b)/2:], '\n'))
		if line := s.firstLine(t, 15*time.Second); !strings.HasPrefix(line, "IDLE: ") || !strings.Contains(s.out.String(), "the plan") {
			t.Fatalf("got:\n%s", s.out.String())
		}
	})
	t.Run("a foreground agent is work, not a gate", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		d.add(assistant("tool_use", toolUse("u1", "Agent", nil)))
		d.watch("--worktree", d.wt, "--gate", "1").running(t, 5*time.Second)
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
	// A usage limit or an API error ends a turn with stop_sequence, and a
	// local command (/model) writes user entries that no turn answers.
	t.Run("a turn ended by a usage limit is IDLE", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		d.add(assistant("stop_sequence", map[string]any{"type": "text", "text": "You've hit your 5-hour limit"}),
			userText("<command-name>/model</command-name>"), userText("<local-command-stdout>Set model</local-command-stdout>"))
		s := d.watch("--worktree", d.wt)
		if line := s.firstLine(t, 15*time.Second); !strings.HasPrefix(line, "IDLE: ") {
			t.Fatalf("first line %q, want IDLE", line)
		}
		if !strings.Contains(s.out.String(), "5-hour limit") {
			t.Fatalf("no limit message in:\n%s", s.out.String())
		}
	})
	// Claude Code writes no call-started for a read-only tool, or for a call
	// queued behind a running one.
	t.Run("a read-only or queued tool is not a gate, one waiting past --gate is", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		d.add(assistant("tool_use", toolUse("u1", "Bash", nil), toolUse("u2", "Bash", nil)), callStarted("u1"))
		s := d.watch("--worktree", d.wt, "--gate", "3")
		s.running(t, 5*time.Second)
		d.add(toolResult("u1", "ok"), toolResult("u2", "ok"), assistant("tool_use", toolUse("u3", "Read", nil)))
		s.running(t, 2*time.Second)
		d.add(toolResult("u3", "ok"), assistant("tool_use", toolUse("u4", "mcp__cutie__add_comment", nil)))
		if line := s.firstLine(t, 10*time.Second); line != "BLOCKED: impl-t1 is at a gate (mcp__cutie__add_comment)" {
			t.Fatalf("first line %q, want BLOCKED at add_comment", line)
		}
	})
	const completed = "<status>completed</status>"
	for name, launched := range map[string][3]string{
		"Monitor":                 {"Monitor", "Monitor started (task b1, expires in 20m unless the source ends first)", completed},
		"Monitor that expires":    {"Monitor", "Monitor started (task b1, expires in 20m unless the source ends first)", "<event>[Monitor expired after 20m with 0 events delivered.]</event>"},
		"agent":                   {"Agent", "Async agent launched successfully. (internal)\nagentId: b1 (internal ID)", completed},
		"command that timed out":  {"Bash", "Command did not complete within its 120s timeout and was moved to the background (ID: b1).", completed},
		"command moved to the bg": {"Bash", "Command was moved to the background (ID: b1) so that a message can reach you", completed},
	} {
		t.Run("a running "+name+" is background work until it ends", func(t *testing.T) {
			t.Parallel()
			d := newDesktopTranscript(t)
			d.add(assistant("tool_use", toolUse("u1", launched[0], nil)), callStarted("u1"), toolResult("u1", launched[1]), reply("waiting"))
			s := d.watch("--worktree", d.wt)
			s.running(t, 5*time.Second)
			d.add(userText("<task-notification>\n<task-id>b1</task-id>\n"+launched[2]+"\n</task-notification>"), reply("done"))
			if line := s.firstLine(t, 15*time.Second); !strings.HasPrefix(line, "IDLE: ") {
				t.Fatalf("first line %q, want IDLE", line)
			}
		})
	}
	// TaskStop sends no task-notification, and a command can print the
	// words of a background start.
	t.Run("a job ended by TaskStop, or only quoted, is not a shell", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		d.add(assistant("tool_use", toolUse("u1", "Bash", nil)), callStarted("u1"), toolResult("u1", "Command running in background with ID: b1."),
			assistant("tool_use", toolUse("u2", "TaskStop", nil)), callStarted("u2"), toolResult("u2", `{"message":"Successfully stopped task: b1 (make dev)"}`),
			assistant("tool_use", toolUse("u3", "Bash", nil)), toolResult("u3", "notes.md: Command running in background with ID: b9."), reply("done"))
		s := d.watch("--worktree", d.wt)
		if line := s.firstLine(t, 15*time.Second); !strings.HasPrefix(line, "IDLE: ") {
			t.Fatalf("first line %q, want IDLE", line)
		}
	})
	// The human may answer before the re-arm: the turn's end must still wake.
	t.Run("parked, already working when armed: the turn's end is RESUMED", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		s := d.watch("--parked")
		s.running(t, 3*time.Second)
		d.add(reply("the plan"))
		if line := s.firstLine(t, 10*time.Second); !strings.HasPrefix(line, "RESUMED") {
			t.Fatalf("first line %q, want RESUMED", line)
		}
	})
	t.Run("parked: this repo's worker, not a newer namesake elsewhere", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		repo := t.TempDir()
		if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
			t.Fatalf("git init: %v %s", err, out)
		}
		repo, err := filepath.EvalSymlinks(repo)
		if err != nil {
			t.Fatal(err)
		}
		other := d.path
		mine := filepath.Join(filepath.Dir(filepath.Dir(d.path)), projectSlug(repo+"/.claude/worktrees/t-1-x"), "s1.jsonl")
		if err := os.MkdirAll(filepath.Dir(mine), 0o755); err != nil {
			t.Fatal(err)
		}
		d.path = mine
		d.add(map[string]any{"type": "custom-title", "customTitle": "impl-t1: T-1 implement"}, reply("waiting"))
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(mine, old, old); err != nil {
			t.Fatal(err)
		}
		d.path = other
		d.add(reply("someone else's"))
		s := startScript(t, append(d.env, "GIT_DIR="+filepath.Join(repo, ".git")), filepath.Join(d.dir, "backends/claude-desktop-phase-done.sh"),
			"impl-t1", "--parked", "--interval", "1", "--max", "30")
		s.running(t, 3*time.Second)
		d.path = mine
		d.add(userText("the decision"), reply("mine carries on"))
		if line := s.firstLine(t, 10*time.Second); !strings.HasPrefix(line, "RESUMED") || !strings.Contains(s.out.String(), "mine carries on") {
			t.Fatalf("got:\n%s", s.out.String())
		}
	})
	// Re-armed after BLOCKED: the reported gate stays quiet, whatever comes
	// after the human's answer doesn't, answered before the re-arm or not.
	t.Run("watch.sh --gated: past the reported gate, then IDLE or the next gate", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		d.add(assistant("tool_use", toolUse("q1", "AskUserQuestion", nil)))
		s := startScript(t, d.env, filepath.Join(d.dir, "watch.sh"), "--ids", "T-1", "--since", "1", "--backend", "claude-desktop", "--gated", "impl-t1", d.wt, "HEAD", "q1")
		s.running(t, 12*time.Second)
		d.add(toolResult("q1", "yes"), assistant("tool_use", toolUse("q2", "ExitPlanMode", nil)))
		if line := s.firstLine(t, 20*time.Second); line != "WORKER impl-t1 BLOCKED: impl-t1 is at a gate (ExitPlanMode)" {
			t.Fatalf("got:\n%s", s.out.String())
		}
	})
	// The app defers a worker's question and ends its run; a relayed answer
	// starts a new turn, and the question never gets a result.
	t.Run("gated, answered by message: the dead question hides no later gate", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		d.add(message("m1", toolUse("q1", "AskUserQuestion", nil)))
		s := d.watch("--worktree", d.wt, "--gated", "q1", "--gate", "2")
		s.running(t, 3*time.Second)
		d.add(peerText("the answer"), message("m2", toolUse("u1", "Bash", nil)), callStarted("u1"), toolResult("u1", "ok"),
			message("m3", toolUse("u2", "mcp__cutie__add_comment", nil)))
		if line := s.firstLine(t, 10*time.Second); line != "BLOCKED: impl-t1 is at a gate (mcp__cutie__add_comment)" {
			t.Fatalf("first line %q, want BLOCKED at add_comment", line)
		}
	})
	t.Run("gated, a second gate raised before the re-arm is BLOCKED", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		d.add(message("m1", toolUse("q1", "AskUserQuestion", nil)), toolResult("q1", "yes"), message("m2", toolUse("q2", "AskUserQuestion", nil)))
		s := d.watch("--worktree", d.wt, "--gated", "q1")
		if line := s.firstLine(t, 10*time.Second); !strings.HasPrefix(line, "BLOCKED: ") || !strings.Contains(s.out.String(), "\ngate id: q2\n") {
			t.Fatalf("got:\n%s", s.out.String())
		}
	})
	t.Run("gated, answered before the re-arm: IDLE", func(t *testing.T) {
		t.Parallel()
		d := newDesktopTranscript(t)
		d.add(assistant("tool_use", toolUse("q1", "AskUserQuestion", nil)), toolResult("q1", "yes"), reply("the plan"))
		s := d.watch("--worktree", d.wt, "--gated", "q1")
		if line := s.firstLine(t, 15*time.Second); !strings.HasPrefix(line, "IDLE: ") {
			t.Fatalf("first line %q, want IDLE", line)
		}
	})
}
