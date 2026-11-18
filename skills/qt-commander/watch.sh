#!/usr/bin/env bash
# watch.sh: qt-commander's one wait. It keeps your leases alive and wakes you
# when something needs your judgement.
#
# Run it as a background job of your agent harness (never `&`), one at a time,
# re-armed after every wake. It watches three sources and exits on the first:
#   board    `qt watch --hold`: outside comments on --ids, and renews the leases
#            you hold on them (never claims). Until qt has --hold, this script
#            renews them itself with `qt heartbeat`.
#   workers  the backend's per-worker watcher, one per --worker. This script
#            knows nothing about any backend beyond that contract:
#              backends/<name>-phase-done.sh <agent> --worktree P --base SHA --max S
#            exits with one line (FINISHED, BLOCKED, GONE, ERROR or TIMEOUT,
#            plus any outcomes that backend documents), then details.
#   clock    --max seconds with nothing to report
#
# Output: one line saying what happened, then details, and always a last line
# `next: --since N` to re-arm with. First lines:
#   WORKER <agent> <the backend watcher's own output, unchanged>
#   COMMENT <the qt watch event line>
#   LEASE-LOST <id>: <why>     a renewal failed: the lease expired, someone
#                              else holds it, or the ticket moved without you
#   TIMEOUT                    --max passed quietly (leases were renewed)
#   ERROR <what>               the board watch failed; fix, then re-arm
#
# usage: watch.sh --ids T-1,T-2 --since N [--exclude-actor me]
#                 [--backend NAME --worker AGENT WORKTREE BASE...]
#                 [--max 3600] [--renew 600]
#
# --ids      every ticket whose lease you hold (comments on them wake you too)
# --since    your handled-through comment cursor H
# --worker   a live worker: its agent name, worktree path and START sha
# --renew    seconds between renewals; keep it well under the lease ttl
#            (default 600 for qt-commander's 1800 s leases)
# --max      quiet wake-up; long by default, since renewing no longer needs you
#
# Runs on bash 3.2 (macOS): no associative arrays, and every array that can be
# empty expands as ${a[@]+"${a[@]}"}, since `set -u` rejects it before 4.4.
set -u
here=$(cd "$(dirname "$0")" && pwd)
ids=""; since=""; exclude=(); backend=""; max=3600; renew=600; workers=()
while [ $# -gt 0 ]; do
  case "$1" in
    --ids) ids="$2"; shift 2 ;;
    --since) since="$2"; shift 2 ;;
    --exclude-actor) exclude=(--exclude-actor "$2"); shift 2 ;;
    --worker) workers+=("$2|$3|$4"); shift 4 ;;
    --backend) backend="$2"; shift 2 ;;
    --max) max="$2"; shift 2 ;;
    --renew) renew="$2"; shift 2 ;;
    *) echo "ERROR unknown argument: $1"; exit 2 ;;
  esac
done
[ -n "$ids" ] || { echo "ERROR --ids is required (the tickets whose leases you hold)"; exit 2; }
[ -n "$since" ] || { echo "ERROR --since is required (your comment cursor H)"; exit 2; }
if [ ${#workers[@]} -gt 0 ]; then
  [ -n "$backend" ] || { echo "ERROR --backend is required with --worker (the backend you chose for this session)"; exit 2; }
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

# board: comments, plus lease renewal (by qt itself when it has --hold)
hold=(); qt watch --help 2>/dev/null | grep -q -- '--hold' && hold=(--hold)
qt watch --ids "$ids" --types comment.added ${exclude[@]+"${exclude[@]}"} ${hold[@]+"${hold[@]}"} \
  --once --timeout "$((max + 60))s" --since "$since" >"$tmp/board" 2>&1 &
pids+=($!); board_pid=$!

# interim renewal, until qt watch has --hold: renew now, then every --renew s.
# Its stdout is not ours: a child holding our stdout keeps the harness job (or
# a pipe) open after we exit. Its sleep dies with it, so nothing is orphaned.
if [ ${#hold[@]} -eq 0 ]; then
  (
    sp=""; trap '[ -n "$sp" ] && kill "$sp" 2>/dev/null; exit 0' TERM
    while :; do
      for id in ${ids//,/ }; do
        if ! out=$(qt heartbeat "$id" 2>&1); then
          printf 'LEASE-LOST %s: %s\n' "$id" "${out#Error: }" >"$tmp/lease"; exit 0
        fi
      done
      sleep "$renew" & sp=$!; wait "$sp"
    done
  ) >/dev/null 2>&1 &
  pids+=($!)
fi

# workers: one backend watcher each, outliving --max so the clock decides
wnames=(); wpids=()
for w in ${workers[@]+"${workers[@]}"}; do
  IFS='|' read -r name wt base <<<"$w"
  bash "$phase" "$name" --worktree "$wt" --base "$base" --max "$((max + 120))" >"$tmp/w-$name" 2>&1 &
  wnames+=("$name"); wpids+=($!); pids+=($!)
done

start=$(date +%s)
while :; do
  if [ -s "$tmp/lease" ]; then cat "$tmp/lease"; done_line "$since"; exit 0; fi
  if ! kill -0 "$board_pid" 2>/dev/null; then
    wait "$board_pid"; rc=$?
    next=$(grep -o 'next: --since [0-9]*' "$tmp/board" | tail -1 | grep -o '[0-9]*$')
    event=$(grep -v '^(next: --since' "$tmp/board" | grep -v '^[[:space:]]*$')
    if [ -n "$event" ] && [ "$rc" -eq 0 ] && [ -n "$next" ]; then
      printf 'COMMENT %s\n' "$event"; done_line "$next"
    elif [ "$rc" -eq 0 ] && [ -n "$next" ]; then
      echo "TIMEOUT: nothing for ${max}s; leases renewed"; done_line "$next"
    elif grep -qi 'lease' "$tmp/board" && [ ${#hold[@]} -gt 0 ]; then
      printf 'LEASE-LOST %s\n' "$event"; done_line "${next:-$since}"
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
  if [ $(( $(date +%s) - start )) -ge "$max" ]; then
    echo "TIMEOUT: nothing for ${max}s; leases renewed"; done_line "$since"; exit 0
  fi
  sleep 2
done
