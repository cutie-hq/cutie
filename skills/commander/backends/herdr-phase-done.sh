#!/usr/bin/env bash
# herdr-phase-done.sh: has this Herdr worker agent come to rest, or stopped at
# a gate? Rest is never a completion: a stage reports by its outcome comment on
# the board (watch.sh wakes on it). At rest without one, the worker has a plan
# or question in a plain reply, stopped without its outcome, or is waiting.
#
# Run it as a background job of your agent harness (never `&`): it exits with
# one line saying what happened, then details.
#
# Why sample instead of trusting one status read:
#   - `done`/`idle` also show between turns while a background shell (a test
#     run, a dev server start) is still going, so one sample fires early.
#   - Herdr reports Claude's plan dialog ("Would you like to proceed?") and
#     Codex's plan menu ("Implement this plan?") as `idle` or `done`, not
#     `blocked`, so the pane itself is checked for a gate.
#   - a single `blocked` sample can be stale, taken the instant a gate closed.
#   - a watcher must never die silently: on --max it says TIMEOUT so you re-arm.
#
# At rest = for --quiet seconds: status done/idle, no gate on screen, no
# "esc to interrupt" and no running-shell marker in the pane footer ("N
# shell(s)", "N monitor(s)"; current Claude Code: "N background task(s)";
# Codex: "N background terminal(s)"), and the pane text unchanged.
#
# Outcomes (first line):
#   IDLE             at rest; prints commits since --base and the report tail
#   BLOCKED          a gate on 2 consecutive samples (Herdr's `blocked`, or a
#                    plan dialog / question on screen); prints the visible gate
#   IDLE-WITH-SHELL  idle, pane unchanged for --shell-quiet seconds, a shell
#                    still listed: a kept server or a long job
#   TIMEOUT          --max seconds passed (never with --max 0); still working (re-arm)
#   GONE             the agent is no longer listed (2 samples)
#   ERROR            herdr's agent list couldn't be read for 5 samples
#
# --parked: the worker is parked, waiting on the human's decision. At rest or
# at a gate is expected, so IDLE, BLOCKED and IDLE-WITH-SHELL don't fire;
# it exits only with GONE, ERROR, TIMEOUT or
#   RESUMED          seen not working, then `working` on 2 consecutive samples:
#                    a message (the decision, or a liaison's question) reached
#                    it. A worker still working when this starts must come to
#                    rest first, so re-arming mid-answer doesn't fire at once.
#
# usage: herdr-phase-done.sh <agent> [--worktree PATH --base SHA] [--parked]
#                      [--interval 5] [--quiet 20] [--shell-quiet 600]
#                      [--max 840] [--report 60]
#
# Samples are cheap (one socket call and one pane read), so the interval is
# short; --quiet is what guards against firing between turns.
# --max defaults to 840 s, under half of commander's 1800 s lease, so the
# commander wakes in time to heartbeat even while a worker is still busy.
# --max 0 means no clock: commander's watch.sh passes it when it has none.
# --shell-quiet must stay under --max, or IDLE-WITH-SHELL could never fire.
set -u
agent="${1:?usage: herdr-phase-done.sh <agent> [--worktree PATH --base SHA] [--parked] [--interval S] [--quiet S] [--shell-quiet S] [--max S] [--report N]}"
shift
wt=""; base=""; parked=0; every=5; quiet=20; shell_quiet=600; max=840; report=60
while [ $# -gt 0 ]; do
  case "$1" in
    --worktree) wt="$2"; shift 2 ;;
    --base) base="$2"; shift 2 ;;
    --parked) parked=1; shift ;;
    --interval) every="$2"; shift 2 ;;
    --quiet) quiet="$2"; shift 2 ;;
    --shell-quiet) shell_quiet="$2"; shift 2 ;;
    --max) max="$2"; shift 2 ;;
    --report) report="$2"; shift 2 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

# Gate prompts Herdr may not classify as `blocked`, matched against the bottom
# of the visible screen only (so a worker quoting one in its output doesn't
# count once it has scrolled up).
gate_re='Would you like to proceed\?|Do you want to proceed\?|Do you want to make this edit|Enter to select · ↑/↓ to navigate|Implement this plan\?'

# status prints the agent's state, "gone" if it isn't listed, or "unknown" if
# the list call itself failed (one failed call must not read as GONE).
status() {
  local out
  out=$(herdr agent list 2>/dev/null) || { echo unknown; return; }
  printf '%s' "$out" | python3 -c "
import sys, json
try: agents = json.load(sys.stdin)['result']['agents']
except Exception: print('unknown'); sys.exit()
a = [x for x in agents if x.get('name') == sys.argv[1]]
print(a[0]['agent_status'] if a else 'gone')" "$agent" 2>/dev/null || echo unknown
}
# kind prints the agent's kind (claude, opencode, codex), or nothing.
kind() {
  herdr agent list 2>/dev/null | python3 -c "
import sys, json
a = [x for x in json.load(sys.stdin)['result']['agents'] if x.get('name') == sys.argv[1]]
print(a[0].get('agent', '') if a else '')" "$agent" 2>/dev/null
}
# opencode_reply prints an OpenCode worker's last reply from its session (the
# newest titled with the agent's name in --worktree, else the newest there).
# Its screen can't stand in: the TUI draws a sidebar on the transcript's rows.
opencode_reply() {
  local ses
  ses=$(opencode api get /api/session 2>/dev/null | python3 -c "
import sys, json
s = [x for x in json.load(sys.stdin)['data'] if x.get('location', {}).get('directory') == sys.argv[2]]
s = [x for x in s if x.get('title') == sys.argv[1]] or s
print(s[0]['id'] if s else '')" "$agent" "$wt" 2>/dev/null)
  [ -n "$ses" ] || return 1
  opencode api get "/api/session/$ses/message" 2>/dev/null | python3 -c "
import sys, json
for m in json.load(sys.stdin)['data']:
    if m.get('type') != 'assistant': continue
    t = '\n'.join(p.get('text', '') for p in m.get('content', []) if p.get('type') == 'text').strip()
    if t: print(t); break" 2>/dev/null
}
recent() { herdr agent read "$agent" --source recent-unwrapped --lines "$1" 2>/dev/null; }
visible() { herdr agent read "$agent" --source visible 2>/dev/null; }
# bottom N non-blank lines of a screen
bottom() { grep -v -E '^[[:space:]│]*$' | tail -"$1"; }

details() {
  if [ -n "$wt" ]; then
    echo "branch: $(git -C "$wt" branch --show-current 2>/dev/null)  head: $(git -C "$wt" rev-parse --short HEAD 2>/dev/null)"
    if [ -n "$base" ]; then
      echo "commits since ${base:0:8}:"
      git -C "$wt" log --oneline "$base"..HEAD 2>/dev/null
    fi
    echo "uncommitted:"
    git -C "$wt" status --short 2>/dev/null | head -20
  fi
  local reply=""
  [ -n "$wt" ] && [ "$(kind)" = opencode ] && reply=$(opencode_reply)
  if [ -n "$reply" ]; then
    echo "--- $agent's last reply (from its OpenCode session; last $report lines)"
    printf '%s\n' "$reply" | tail -"$report"
  else
    echo "--- last $report lines of $agent"
    recent "$report" | grep -v -E '^[[:space:]│]*$'
  fi
}

start=$(date +%s); gated=0; gone=0; unknown=0; rested=0; busy=0; prev=""
since=""        # when the pane was last seen changing (or busy)
shell_since=""  # when the idle-with-shell stretch began
while :; do
  now=$(date +%s)
  st=$(status)
  [ "$st" = gone ] && gone=$((gone + 1)) || gone=0
  [ "$st" = unknown ] && unknown=$((unknown + 1)) || unknown=0
  if [ "$unknown" -ge 5 ]; then
    echo "ERROR: can't read $agent's status from herdr (5 samples): check herdr is running and python3 is installed"
    exit 0
  fi
  if [ "$st" = gone ]; then
    since=""; shell_since=""; gated=0
    if [ "$gone" -ge 2 ]; then echo "GONE: $agent is no longer listed"; exit 0; fi
  elif [ "$parked" = 1 ]; then
    case "$st" in
      working) [ "$rested" = 1 ] && busy=$((busy + 1)) ;;
      unknown) ;;
      *) rested=1; busy=0 ;;
    esac
    if [ "$busy" -ge 2 ]; then
      echo "RESUMED: $agent is working again after being parked"
      details; exit 0
    fi
  else
    screen=$(visible)
    foot=$(printf '%s\n' "$screen" | bottom 25)
    if [ "$st" = blocked ] || printf '%s\n' "$foot" | grep -q -E "$gate_re"; then
      gated=$((gated + 1)); since=""; shell_since=""
      if [ "$gated" -ge 2 ]; then
        echo "BLOCKED: $agent is at a gate (herdr status: $st)"
        printf '%s\n' "$screen" | bottom 80
        exit 0
      fi
    else
      gated=0
      case "$st" in
        done|idle)
          tail4=$(printf '%s\n' "$foot" | tail -4)
          cur=$(printf '%s' "$foot" | cksum)
          if printf '%s' "$tail4" | grep -q 'esc to interrupt' || [ "$cur" != "$prev" ]; then
            since=$now; shell_since=""
          elif printf '%s' "$tail4" | grep -q -E '[0-9]+ (shells?|monitors?|background (terminals?|tasks?))([ ,·]|$)'; then
            since=$now; shell_since=${shell_since:-$now}
          else
            shell_since=""; since=${since:-$now}
          fi
          prev="$cur"
          if [ -z "$shell_since" ] && [ $((now - since)) -ge "$quiet" ]; then
            echo "IDLE: $agent ($st, no running shell, pane unchanged for $((now - since))s) - at rest, not a completion: read the pane"
            details; exit 0
          fi
          if [ -n "$shell_since" ] && [ $((now - shell_since)) -ge "$shell_quiet" ]; then
            echo "IDLE-WITH-SHELL: $agent idle for $((now - shell_since))s with a shell still listed - read the pane: kept server or long job (re-arm)"
            details; exit 0
          fi ;;
        *) since=""; shell_since=""; prev="" ;;
      esac
    fi
  fi
  if [ "$max" -gt 0 ] && [ $((now - start)) -ge "$max" ]; then
    echo "TIMEOUT: $agent still $st after ${max}s - re-arm this watcher"
    details | tail -15; exit 0
  fi
  sleep "$every"
done
