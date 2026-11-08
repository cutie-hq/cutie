#!/usr/bin/env bash
# herdr-phase-done.sh: has this Herdr worker agent finished its stage?
#
# Run it as a background job of your agent harness (never `&`): it exits with
# one line saying what happened, then details.
#
# Why sample instead of trusting one status read:
#   - `done`/`idle` also show between turns while a background shell (a test
#     run, a dev server start) is still going, so one sample fires early.
#   - a single `blocked` sample can be stale, taken the instant a gate closed.
#   - a watcher must never die silently: on --max it says TIMEOUT so you re-arm.
#
# At rest = on --dwell consecutive samples: status done/idle, no
# "esc to interrupt" and no "N shell(s)" in the pane footer, and the pane text
# unchanged since the previous sample.
#
# Outcomes (first line):
#   FINISHED         at rest; prints commits since --base and the report tail
#   BLOCKED          blocked on 2 consecutive samples; prints the visible gate
#   IDLE-WITH-SHELL  idle, pane unchanged for --shell-dwell samples, a shell
#                    still listed: a kept server (finished) or a long job
#   TIMEOUT          --max seconds passed; still working (re-arm)
#   GONE             the agent is no longer listed (2 samples)
#   ERROR            herdr's agent list couldn't be read for 5 samples
#
# usage: herdr-phase-done.sh <agent> [--worktree PATH --base SHA] [--interval 30]
#                      [--dwell 3] [--shell-dwell 20] [--max 840] [--report 60]
#
# --max defaults to 840 s, under half of qt-commander's 1800 s lease, so the
# commander wakes in time to heartbeat even while a worker is still busy.
# --shell-dwell (20 x 30 s = 600 s) must stay under --max / --interval, or
# IDLE-WITH-SHELL could never fire.
set -u
agent="${1:?usage: herdr-phase-done.sh <agent> [--worktree PATH --base SHA] [--interval S] [--dwell N] [--shell-dwell N] [--max S] [--report N]}"
shift
wt=""; base=""; every=30; need=3; shell_need=20; max=840; report=60
while [ $# -gt 0 ]; do
  case "$1" in
    --worktree) wt="$2"; shift 2 ;;
    --base) base="$2"; shift 2 ;;
    --interval) every="$2"; shift 2 ;;
    --dwell) need="$2"; shift 2 ;;
    --shell-dwell) shell_need="$2"; shift 2 ;;
    --max) max="$2"; shift 2 ;;
    --report) report="$2"; shift 2 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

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
recent() { herdr agent read "$agent" --source recent --lines "$1" 2>/dev/null; }
mid_turn() { recent 4 | grep -q 'esc to interrupt'; }
has_shell() { recent 4 | grep -q -E '[0-9]+ (shells?|monitors?)([ ,·]|$)'; }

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
  echo "--- last $report lines of $agent"
  recent "$report" | grep -v -E '^[[:space:]│]*$'
}

start=$(date +%s); run=0; still=0; blocked=0; gone=0; unknown=0; prev=""
while :; do
  st=$(status)
  [ "$st" = gone ] && gone=$((gone + 1)) || gone=0
  [ "$st" = unknown ] && unknown=$((unknown + 1)) || unknown=0
  if [ "$unknown" -ge 5 ]; then
    echo "ERROR: can't read $agent's status from herdr (5 samples): check herdr is running and python3 is installed"
    exit 0
  fi
  case "$st" in
    gone)
      run=0; still=0; blocked=0
      if [ "$gone" -ge 2 ]; then echo "GONE: $agent is no longer listed"; exit 0; fi ;;
    blocked)
      run=0; still=0; blocked=$((blocked + 1))
      if [ "$blocked" -ge 2 ]; then
        echo "BLOCKED: $agent is at a gate"
        herdr agent read "$agent" --source visible 2>/dev/null | grep -v -E '^[[:space:]│]*$' | tail -40
        exit 0
      fi ;;
    done|idle)
      blocked=0
      cur=$(recent 25 | cksum)
      if mid_turn || [ "$cur" != "$prev" ]; then run=0; still=0
      elif has_shell; then run=0; still=$((still + 1))
      else run=$((run + 1)); still=0; fi
      prev="$cur"
      if [ "$run" -ge "$need" ]; then
        echo "FINISHED: $agent ($st, no running shell, pane unchanged for $need checks)"
        details; exit 0
      fi
      if [ "$still" -ge "$shell_need" ]; then
        echo "IDLE-WITH-SHELL: $agent idle, pane unchanged for $shell_need checks, a shell still listed - read the pane: kept server (finished) or long job (re-arm)"
        details; exit 0
      fi ;;
    *) blocked=0; run=0; still=0; prev="" ;;
  esac
  if [ $(( $(date +%s) - start )) -ge "$max" ]; then
    echo "TIMEOUT: $agent still $st after ${max}s - re-arm this watcher"
    details | tail -15; exit 0
  fi
  sleep "$every"
done
