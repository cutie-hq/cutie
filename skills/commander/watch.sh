#!/usr/bin/env bash
# watch.sh: commander's one wait. It keeps your leases alive and wakes you
# when something needs your judgement.
#
# Run it as a background job of your agent harness (never `&`), one at a time,
# re-armed after every wake. It watches three sources and exits on the first:
#   board    `qt watch --hold`: outside comments on --ids, plus outcome
#            comments from anyone (your workers' included: a stage's result),
#            and renews the leases you hold on them, each at half its ttl
#            (never claims; exits 3 when one can't be renewed).
#   workers  the backend's per-worker watcher, one per --worker. This script
#            knows nothing about any backend beyond that contract:
#              backends/<name>-phase-done.sh <agent> --worktree P --base SHA --max S
#            exits with one line (IDLE, BLOCKED, GONE, ERROR or TIMEOUT,
#            plus any outcomes that backend documents), then details. A
#            --parked worker's watcher runs with --parked: it waits for the
#            worker to start working again (RESUMED), not to come to rest.
#            A --gated one's runs with --gated.
#   clock    --max seconds with nothing to report. By default 45 minutes
#            while a --worker works, inside Claude Code's one-hour prompt
#            cache, and none when nothing does (no --worker, or
#            only --parked and --gated): you are waiting on the human, renewing doesn't
#            need you, and a quiet wake has nothing to tell you.
#
# Output: one line saying what happened, then details, and always a last line
# `next: --since N` to re-arm with. First lines:
#   WORKER <agent> <the backend watcher's own output, unchanged>
#   OUTCOME <the qt watch event line>   an outcome comment: a stage's result
#   COMMENT <the qt watch event line>   an outside comment
#   LEASE-LOST <id>: <why>     a renewal failed: the lease expired, someone
#                              else holds it, or the ticket moved without you
#   TIMEOUT                    the clock ran out quietly
#   ERROR <what>               the board watch failed; fix, then re-arm
#
# usage: watch.sh --ids T-1,T-2 --since N [--exclude-actor me]
#                 [--backend NAME --worker AGENT WORKTREE BASE...
#                  --gated AGENT WORKTREE BASE GATE... --parked AGENT...] [--max S]
#
# --ids      every ticket whose lease you hold (comments on them wake you too)
# --since    your handled-through comment cursor H
# --worker   a live worker: its agent name, worktree path and START sha
# --gated    a worker at a gate the human answers, already reported as
#            BLOCKED: wakes you on anything but that gate (GATE, the id its
#            BLOCKED gave). Only with a backend whose doc uses it
# --parked   a parked worker (waiting on the human): its agent name
# --max      a quiet wake-up after S seconds; 0 means none. Default: 2700
#            with a --worker, else 0. Given, it always wins
#
# Runs on bash 3.2 (macOS): no associative arrays, and every array that can be
# empty expands as ${a[@]+"${a[@]}"}, since `set -u` rejects it before 4.4.
set -u
here=$(cd "$(dirname "$0")" && pwd)
ids=""; since=""; exclude=(); backend=""; max=""; working=0; workers=()
while [ $# -gt 0 ]; do
  case "$1" in
    --ids) ids="$2"; shift 2 ;;
    --since) since="$2"; shift 2 ;;
    --exclude-actor) exclude=(--exclude-actor "$2"); shift 2 ;;
    --worker) workers+=("$2|$3|$4|"); working=1; shift 4 ;;
    --gated) workers+=("$2|$3|$4|$5"); shift 5 ;;
    --parked) workers+=("$2|parked||"); shift 2 ;;
    --backend) backend="$2"; shift 2 ;;
    --max) max="$2"; shift 2 ;;
    *) echo "ERROR unknown argument: $1"; exit 2 ;;
  esac
done
[ -n "$ids" ] || { echo "ERROR --ids is required (the tickets whose leases you hold)"; exit 2; }
[ -n "$since" ] || { echo "ERROR --since is required (your comment cursor H)"; exit 2; }
if [ -z "$max" ]; then
  if [ "$working" = 1 ]; then max=2700; else max=0; fi
fi
if [ ${#workers[@]} -gt 0 ]; then
  [ -n "$backend" ] || { echo "ERROR --backend is required with --worker, --gated or --parked (the backend you chose for this session)"; exit 2; }
  phase="$here/backends/$backend-phase-done.sh"
  [ -f "$phase" ] || { echo "ERROR no worker watcher for backend $backend: $phase"; exit 2; }
fi

tmp=$(mktemp -d); pids=()
cleanup() {
  for p in ${pids[@]+"${pids[@]}"}; do kill "$p" 2>/dev/null; done
  rm -rf "$tmp"
}
trap cleanup EXIT
trap 'exit 1' INT TERM
done_line() { echo "next: --since $1"; }

# board: comments, plus renewing the leases on --ids (exit 3: one was lost);
# comment.outcome adds outcome comments, which --exclude-actor never drops;
# --timeout 0s is none
qt watch --ids "$ids" --types comment.added,comment.outcome ${exclude[@]+"${exclude[@]}"} --hold \
  --once --timeout "$(( max > 0 ? max + 60 : 0 ))s" --since "$since" >"$tmp/board" 2>&1 &
pids+=($!); board_pid=$!

# workers: one backend watcher each, outliving --max so the clock decides;
# --max 0 is none
wmax=$(( max > 0 ? max + 120 : 0 ))
wnames=(); wpids=()
for w in ${workers[@]+"${workers[@]}"}; do
  IFS='|' read -r name wt base gated <<<"$w"
  if [ "$wt" = parked ]; then
    bash "$phase" "$name" --parked --max "$wmax" >"$tmp/w-$name" 2>&1 &
  else
    bash "$phase" "$name" --worktree "$wt" --base "$base" ${gated:+--gated "$gated"} --max "$wmax" >"$tmp/w-$name" 2>&1 &
  fi
  wnames+=("$name"); wpids+=($!); pids+=($!)
done

start=$(date +%s)
while :; do
  if ! kill -0 "$board_pid" 2>/dev/null; then
    wait "$board_pid"; rc=$?
    next=$(grep -o 'next: --since [0-9]*' "$tmp/board" | tail -1 | grep -o '[0-9]*$')
    event=$(grep -v '^(next: --since' "$tmp/board" | grep -v '^[[:space:]]*$')
    if [ "$rc" -eq 3 ]; then
      # qt printed "<id> lease lost: <why>"
      printf 'LEASE-LOST %s\n' "$(printf '%s\n' "$event" | sed 's/ lease lost: /: /')"
      done_line "${next:-$since}"
    elif [ -n "$event" ] && [ "$rc" -eq 0 ] && [ -n "$next" ]; then
      # qt prints an outcome comment as "<time> <id> <actor> outcome <value>: <body>"
      if printf '%s\n' "$event" | head -1 | grep -q -E '^[^ ]+ [^ ]+ [^ ]+ outcome (passed|failed): '; then
        printf 'OUTCOME %s\n' "$event"
      else
        printf 'COMMENT %s\n' "$event"
      fi
      done_line "$next"
    elif [ "$rc" -eq 0 ] && [ -n "$next" ]; then
      echo "TIMEOUT: nothing for ${max}s"; done_line "$next"
    else
      printf 'ERROR board watch exited %s: %s\n' "$rc" "$event"; done_line "${next:-$since}"
    fi
    exit 0
  fi
  i=0
  while [ "$i" -lt ${#wpids[@]} ]; do
    if ! kill -0 "${wpids[$i]}" 2>/dev/null; then
      name=${wnames[$i]}
      printf 'WORKER %s ' "$name"; cat "$tmp/w-$name"; done_line "$since"; exit 0
    fi
    i=$((i + 1))
  done
  if [ "$max" -gt 0 ] && [ $(( $(date +%s) - start )) -ge "$max" ]; then
    echo "TIMEOUT: nothing for ${max}s"; done_line "$since"; exit 0
  fi
  sleep 2
done
