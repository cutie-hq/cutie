//go:build !windows

package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeOrca answers the watcher's calls from files in $FAKE_ORCA, one per
// command; a missing file is a failed call, as when Orca isn't running. The
// value "NOW" becomes the current time: a working agent repaints all the time.
const fakeOrca = `#!/usr/bin/env bash
[ -f "$FAKE_ORCA/$1-$2.json" ] && sed "s/\"NOW\"/$(date +%s)000/" "$FAKE_ORCA/$1-$2.json" || { echo '{"ok":false,"error":{"code":"runtime_unavailable"}}'; exit 1; }
`

// fakeOpenCode answers "opencode api get <path>" from
// $FAKE_ORCA/<path with _ for />.json.
const fakeOpenCode = `#!/usr/bin/env bash
cat "$FAKE_ORCA/${3//\//_}.json"
`

type obj = map[string]any

// orcaWorker is a worker titled "impl-t1" in its own worktree dir, as Orca
// reports it: set changes what the next sample sees.
type orcaWorker struct {
	t        *testing.T
	dir      string // the served scripts
	state    string // $FAKE_ORCA
	wt       string
	env      []string
	terminal obj // the terminal list and show entry
	agent    obj // the worktree ps agent row
	screen   []string
}

func newOrcaWorker(t *testing.T) *orcaWorker {
	t.Helper()
	dir, env, _ := commanderScripts(t, "")
	bin, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "orca"), []byte(fakeOrca), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "opencode"), []byte(fakeOpenCode), 0o755); err != nil {
		t.Fatal(err)
	}
	for i, e := range env {
		if p, ok := strings.CutPrefix(e, "PATH="); ok {
			env[i] = "PATH=" + bin + ":" + p
		}
	}
	w := &orcaWorker{t: t, dir: dir, state: state, wt: t.TempDir(), env: append(env, "FAKE_ORCA="+state, "CODEX_HOME="+filepath.Join(state, "codex"))}
	w.terminal = obj{"handle": "term_1", "title": "impl-t1", "connected": true, "agentIdentity": "claude",
		"worktreePath": w.wt, "tabId": "tab", "leafId": "leaf", "lastOutputAt": "NOW"}
	w.agent = obj{"paneKey": "tab:leaf", "state": "working", "stateStartedAt": 1, "mainAgent": obj{"state": "working"}}
	w.screen = []string{"> "}
	w.write()
	return w
}

// set changes the worker's terminal and agent entries; a nil value removes
// the key.
func (w *orcaWorker) set(terminal, agent obj) {
	w.t.Helper()
	for dst, src := range map[*obj]obj{&w.terminal: terminal, &w.agent: agent} {
		for k, v := range src {
			if v == nil {
				delete(*dst, k)
			} else {
				(*dst)[k] = v
			}
		}
	}
	w.write()
}

func (w *orcaWorker) write(others ...obj) {
	w.t.Helper()
	// Another agent's row must never be read as this worker's.
	other := obj{"paneKey": "tab:other", "state": "waiting", "toolName": "Bash"}
	for name, result := range map[string]obj{
		"terminal-list": {"terminals": append([]obj{w.terminal}, others...)},
		"terminal-show": {"terminal": w.terminal},
		"worktree-ps":   {"worktrees": []obj{{"agents": []obj{other}}, {"agents": []obj{w.agent}}}},
		"terminal-read": {"terminal": obj{"tail": w.screen}},
	} {
		b, err := json.Marshal(obj{"ok": true, "result": result})
		if err != nil {
			w.t.Fatal(err)
		}
		// Rename into place, so a sample never reads half a file.
		tmp := filepath.Join(w.state, name+".tmp")
		if err := os.WriteFile(tmp, b, 0o644); err != nil {
			w.t.Fatal(err)
		}
		if err := os.Rename(tmp, filepath.Join(w.state, name+".json")); err != nil {
			w.t.Fatal(err)
		}
	}
}

func (w *orcaWorker) watch(args ...string) *script {
	w.t.Helper()
	return startScript(w.t, w.env, filepath.Join(w.dir, "backends/orca-phase-done.sh"),
		append([]string{"impl-t1", "--interval", "1", "--quiet", "2", "--max", "60"}, args...)...)
}

func (w *orcaWorker) want(s *script, prefix string, contains ...string) {
	w.t.Helper()
	if line := s.firstLine(w.t, 20*time.Second); !strings.HasPrefix(line, prefix) {
		w.t.Fatalf("first line %q, want %s", line, prefix)
	}
	for _, c := range contains {
		if out := s.out.String(); !strings.Contains(out, c) {
			w.t.Fatalf("output lacks %q:\n%s", c, out)
		}
	}
}

func done(reply string) obj {
	return obj{"state": "done", "stateStartedAt": 2, "mainAgent": obj{"state": "done"}, "lastAssistantMessage": reply}
}

// The states are the ones a live Orca 1.4 reported for Claude Code, Codex and
// OpenCode workers (docs/design.md, T-46).
func TestOrcaWatch(t *testing.T) {
	stale := time.Now().Add(-time.Hour).UnixMilli()
	for _, c := range []struct {
		name            string
		terminal, agent obj
		screen          string
		args            []string
		want            string
		contains        []string
	}{
		{name: "at rest: the reply, from Orca", agent: done("Here is my plan"),
			want: "IDLE: ", contains: []string{"--- the last reply of impl-t1", "Here is my plan"}},
		{name: "a question or plan dialog", agent: obj{"state": "waiting", "toolName": "ExitPlanMode"}, screen: "Would you like to proceed?",
			want: "BLOCKED: impl-t1 is at a gate (ExitPlanMode)", contains: []string{"Would you like to proceed?"}},
		{name: "Codex's plan menu: done, but waiting", terminal: obj{"agentWait": obj{"source": "prompt-text", "reason": "agent-interactive-prompt"}}, agent: done(""),
			want: "BLOCKED: impl-t1 is at a gate (agent-interactive-prompt)"},
		{name: "a turn that died stays working", terminal: obj{"lastOutputAt": stale}, screen: "invalid_request_error",
			want: "IDLE: impl-t1 (orca: working, but no output for", contains: []string{"invalid_request_error"}},
		{name: "stays working, no output time", terminal: obj{"lastOutputAt": nil}, args: []string{"--stall", "3"},
			want: "IDLE: impl-t1 (orca: working, but no output for"},
		{name: "a cut reply says so", agent: done(strings.Repeat("plan ", 1600)), want: "IDLE: ", contains: []string{"NOT THE WHOLE REPLY"}},
		{name: "Claude Code's background job", agent: obj{"mainAgent": obj{"state": "done"}, "workingMode": "monitoring"}, args: []string{"--shell-quiet", "3"},
			want: "IDLE-WITH-SHELL: "},
		{name: "a background job only the footer shows", agent: done(""), screen: "gpt · 1 background terminal · /ps", args: []string{"--shell-quiet", "3"},
			want: "IDLE-WITH-SHELL: "},
		{name: "the agent exited", terminal: obj{"agentIdentity": nil}, want: "GONE: no agent runs in the terminal titled impl-t1"},
		{name: "no such terminal", terminal: obj{"title": "impl-t2"}, want: "GONE: no live terminal is titled impl-t1"},
		{name: "same name in another worktree", args: []string{"--worktree", "/elsewhere"}, want: "GONE: "},
		{name: "still working", args: []string{"--max", "3"}, want: "TIMEOUT: impl-t1 still working"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newOrcaWorker(t)
			if c.screen != "" {
				w.screen = []string{c.screen}
			}
			w.set(c.terminal, c.agent)
			w.want(w.watch(c.args...), c.want, c.contains...)
		})
	}
	t.Run("two live agents of that name", func(t *testing.T) {
		t.Parallel()
		w := newOrcaWorker(t)
		w.write(obj{"title": "impl-t1", "connected": true, "agentIdentity": "claude", "worktreePath": "/other/repo"})
		w.want(w.watch(), "ERROR: several live agents are titled impl-t1", "/other/repo")
	})
	t.Run("orca not running", func(t *testing.T) {
		t.Parallel()
		w := newOrcaWorker(t)
		if err := os.Remove(filepath.Join(w.state, "terminal-list.json")); err != nil {
			t.Fatal(err)
		}
		w.want(w.watch(), "ERROR: cannot read impl-t1 from orca")
	})
	// Codex 0.179's two gates that Orca doesn't report. The plan is read
	// whole from the session file: the screen shows only its end.
	codex := func(t *testing.T, state string, screen ...string) *orcaWorker {
		w := newOrcaWorker(t)
		w.screen = screen
		w.set(obj{"agentIdentity": "codex"}, obj{"state": state, "mainAgent": obj{"state": state}})
		return w
	}
	t.Run("Codex 0.179's plan menu", func(t *testing.T) {
		t.Parallel()
		w := codex(t, "done", "70. last step", "Implement this plan?", "› 1. Yes, implement this plan", "enter select · esc back")
		day := filepath.Join(w.state, "codex/sessions/2026/12/22")
		if err := os.MkdirAll(day, 0o755); err != nil {
			t.Fatal(err)
		}
		// The worker's own session is the oldest: the newer ones are another
		// worktree's, and the reviewer --approve-for-me runs in this one.
		for i, s := range []struct{ cwd, source, text string }{
			{w.wt, `"cli"`, "1. first step"},
			{"/elsewhere", `"cli"`, "another worktree"},
			{w.wt, `{"subagent":{"other":"guardian"}}`, "the reviewer"},
		} {
			lines := `{"type":"session_meta","payload":{"cwd":"` + s.cwd + `","source":` + s.source + `}}` + "\n" +
				`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"` + s.text + `\n70. last step"}]}}` + "\n"
			f := filepath.Join(day, "rollout-"+strconv.Itoa(i)+".jsonl")
			if err := os.WriteFile(f, []byte(lines), 0o644); err != nil {
				t.Fatal(err)
			}
			at := time.Now().Add(time.Duration(i-3) * time.Minute)
			if err := os.Chtimes(f, at, at); err != nil {
				t.Fatal(err)
			}
		}
		w.want(w.watch(), "BLOCKED: impl-t1 is at a gate (plan menu)", "--- the plan\n1. first step\n70. last step", "enter select")
	})
	t.Run("Codex's queued question", func(t *testing.T) {
		t.Parallel()
		w := codex(t, "working", "• Working (26s • esc to interrupt)", "? 1 question", "shift+← to answer", "› Ask Codex to do anything")
		w.want(w.watch(), "BLOCKED: impl-t1 is at a gate (a queued question)")
	})
	t.Run("OpenCode's whole reply", func(t *testing.T) {
		t.Parallel()
		w := newOrcaWorker(t)
		at := obj{"directory": w.wt}
		for name, data := range map[string][]obj{
			"_api_session": {{"id": "s2", "title": "rev-t1", "location": at}, {"id": "s1", "title": "impl-t1", "location": at}},
			"_api_session_s1_message": {{"type": "user", "content": []obj{}},
				{"type": "assistant", "content": []obj{{"type": "text", "text": "the whole plan"}}},
				{"type": "assistant", "content": []obj{{"type": "text", "text": "an older reply"}}}},
		} {
			b, _ := json.Marshal(obj{"data": data})
			if err := os.WriteFile(filepath.Join(w.state, name+".json"), b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		w.set(obj{"agentIdentity": "opencode"}, done("the whole pl"))
		w.want(w.watch(), "IDLE: ", "\nthe whole plan\n")
	})
	// The footer is the only sign of some background jobs: a failed read of
	// it must not pass for none.
	t.Run("the footer can't be read", func(t *testing.T) {
		t.Parallel()
		w := newOrcaWorker(t)
		w.set(nil, done("ok"))
		read := filepath.Join(w.state, "terminal-read.json")
		if err := os.Rename(read, read+".gone"); err != nil {
			t.Fatal(err)
		}
		s := w.watch()
		s.running(t, 6*time.Second)
		if err := os.Rename(read+".gone", read); err != nil {
			t.Fatal(err)
		}
		w.want(s, "IDLE: ")
	})
	// A short turn between two samples restarts the background job's clock.
	t.Run("a new turn restarts the shell clock", func(t *testing.T) {
		t.Parallel()
		w := newOrcaWorker(t)
		w.screen = []string{"1 background terminal"}
		w.set(nil, done("first"))
		s := w.watch("--quiet", "1", "--shell-quiet", "8")
		s.running(t, 7*time.Second)
		w.set(nil, obj{"stateStartedAt": 3})
		s.running(t, 6*time.Second)
		w.want(s, "IDLE-WITH-SHELL: ")
	})
	// `done` shows between turns: a new turn restarts the wait.
	t.Run("done between turns is not rest", func(t *testing.T) {
		t.Parallel()
		w := newOrcaWorker(t)
		w.set(nil, done("first"))
		s := w.watch("--quiet", "5")
		s.running(t, 3*time.Second)
		w.set(nil, obj{"state": "working", "mainAgent": obj{"state": "working"}})
		s.running(t, 5*time.Second)
		w.set(nil, done("second"))
		w.want(s, "IDLE: ", "second")
	})
}

// A parked worker waits on the human: neither rest nor a gate fires, only
// work that starts after it.
func TestOrcaParkedWatch(t *testing.T) {
	t.Run("at a gate, then resumed", func(t *testing.T) {
		t.Parallel()
		w := newOrcaWorker(t)
		w.set(nil, obj{"state": "waiting", "toolName": "ExitPlanMode"})
		s := w.watch("--parked")
		s.running(t, 5*time.Second)
		w.set(nil, obj{"state": "working"})
		w.want(s, "RESUMED: ")
	})
	t.Run("parked while working: rest first", func(t *testing.T) {
		t.Parallel()
		w := newOrcaWorker(t)
		s := w.watch("--parked")
		s.running(t, 4*time.Second)
		w.set(nil, done(""))
		s.running(t, 4*time.Second)
		w.set(nil, obj{"state": "working", "mainAgent": obj{"state": "working"}})
		w.want(s, "RESUMED: ")
	})
	// A dead turn stays "working": opening its tab repaints it once.
	t.Run("one repaint is not work", func(t *testing.T) {
		t.Parallel()
		w := newOrcaWorker(t)
		w.set(obj{"lastOutputAt": time.Now().Add(-time.Hour).UnixMilli()}, nil)
		s := w.watch("--parked")
		s.running(t, 3*time.Second)
		w.set(obj{"lastOutputAt": time.Now().UnixMilli()}, nil)
		s.running(t, 5*time.Second)
		w.set(obj{"lastOutputAt": "NOW"}, nil)
		w.want(s, "RESUMED: ")
	})
	t.Run("watch.sh", func(t *testing.T) {
		t.Parallel()
		w := newOrcaWorker(t)
		w.set(nil, obj{"state": "waiting", "toolName": "ExitPlanMode"})
		s := startScript(t, w.env, filepath.Join(w.dir, "watch.sh"), "--ids", "T-1", "--since", "1",
			"--backend", "orca", "--worker", "impl-t1", w.wt, "HEAD", "--max", "60")
		w.want(s, "WORKER impl-t1 BLOCKED")
	})
}
