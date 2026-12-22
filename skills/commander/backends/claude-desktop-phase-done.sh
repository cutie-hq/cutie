#!/usr/bin/env bash
# claude-desktop-phase-done.sh: has this Claude Desktop worker session come to
# rest, or stopped at a gate? Rest is never a completion: a stage reports by
# its outcome comment on the board (watch.sh wakes on it). At rest without
# one, the worker has a plan or question in a plain reply, stopped without its
# outcome, or is waiting.
#
# Run it as a background job of your agent harness (never `&`): it exits with
# one line saying what happened, then details.
#
# Claude Desktop has no CLI to ask a session's state, so this reads the
# worker's Claude Code transcript: the newest
#   ${CLAUDE_CONFIG_DIR:-$HOME/.claude}/projects/<worktree path, each
#   non-alphanumeric as ->/<session>.jsonl
# whose title (`agent-name`, `custom-title`) is the agent name, or starts
# with it and a space or colon. The session's title must start with it.
#
# What the transcript says (only new bytes are read each sample):
#   - an assistant entry last, with a stop_reason other than tool_use or
#     pause_turn: the turn ended (end_turn; stop_sequence at a usage limit or
#     an API error);
#   - a tool_use with neither a `call-started` entry nor a tool_result, and no
#     other tool running: a gate, at once for AskUserQuestion and
#     ExitPlanMode, for any other tool (a permission prompt) once the same
#     call has waited --gate seconds. `call-started` is written once a tool
#     really runs, but never for a read-only one, and a call can be queued
#     behind a running one: only the wait tells those from a prompt. An Agent
#     call is never a gate, and a prompt inside a subagent isn't seen (its
#     transcript is another file): it reads as working;
#   - a tool_result that starts a background command, Monitor or agent, and
#     no later <task-notification> with its id and a status, nor a TaskStop
#     of it: a background job still running.
#
# At rest = for --quiet seconds: the turn ended, no gate, no background job,
# and the transcript unchanged. A turn that ended with the reply `standby`
# (a worker started on standby, not briefed yet) is not at rest, so arming
# the watcher just before the brief lands doesn't fire.
#
# Outcomes (first line):
#   IDLE             at rest; prints commits since --base and the last reply
#   BLOCKED          a gate on 2 consecutive samples; prints `gate id: ID`
#                    (for --gated) and the gate
#   IDLE-WITH-SHELL  the turn ended, transcript unchanged for --shell-quiet
#                    seconds, a background job still running: a kept server
#                    or a long job
#   TIMEOUT          --max seconds passed (never with --max 0); still working (re-arm)
#   ERROR            no transcript titled <agent> (for --worktree), for 5
#                    samples (or python3 failed)
# A transcript can't tell that a session ended: there is no GONE. On IDLE,
# commander checks the session with list_sessions.
#
# --parked: the worker is parked, waiting on the human's decision. At rest or
# at a gate is expected, so IDLE, BLOCKED and IDLE-WITH-SHELL don't fire;
# it exits only with ERROR, TIMEOUT or
#   RESUMED          seen not working, then working on 2 consecutive samples,
#                    or a turn ended since this started: a message or an
#                    answer reached it.
#
# --gated ID: re-armed after BLOCKED, while the human answers that gate. The
# gate with that id doesn't fire; everything else does, as usual (IDLE,
# another BLOCKED, ...).
#
# usage: claude-desktop-phase-done.sh <agent> [--worktree PATH --base SHA]
#                      [--parked | --gated ID] [--interval 5] [--quiet 20]
#                      [--gate 60] [--shell-quiet 600] [--max 840]
#                      [--report 60]
#
# Without --worktree (watch.sh's --parked passes none), the transcript is
# looked for by title, among files changed in 14 days: in the worktrees
# commander makes in this repo (<main checkout>/.claude/worktrees/), else in
# every project. Another repo's worker can have the same name.
# --max defaults to 840 s, under half of commander's 1800 s lease; --max 0
# means no clock. --shell-quiet must stay under --max.
set -u
agent="${1:?usage: claude-desktop-phase-done.sh <agent> [--worktree PATH --base SHA] [--parked | --gated ID] [--interval S] [--quiet S] [--gate S] [--shell-quiet S] [--max S] [--report N]}"
shift
wt=""; base=""; parked=0; answered=""; every=5; quiet=20; gate=60; shell_quiet=600; max=840; report=60
while [ $# -gt 0 ]; do
  case "$1" in
    --worktree) wt="$2"; shift 2 ;;
    --base) base="$2"; shift 2 ;;
    --parked) parked=1; shift ;;
    --gated) answered="$2"; shift 2 ;;
    --interval) every="$2"; shift 2 ;;
    --quiet) quiet="$2"; shift 2 ;;
    --gate) gate="$2"; shift 2 ;;
    --shell-quiet) shell_quiet="$2"; shift 2 ;;
    --max) max="$2"; shift 2 ;;
    --report) report="$2"; shift 2 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done
projects="${CLAUDE_CONFIG_DIR:-$HOME/.claude}/projects"
# the worktrees commander makes in this repo, to find a parked worker's
root=$(git rev-parse --path-format=absolute --git-common-dir 2>/dev/null) && root="$(dirname "$root")/.claude/worktrees/"
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT

# transcript reads the worker's transcript and prints one line:
#   none | working | rest | gate <tool> | shell <n>
# then, with "detail", what the last state needs said (the gate's input, or
# the last reply's tail). State between samples is kept in $tmp/state.json,
# so each sample parses only what was appended.
transcript() {
  python3 - "$projects" "$wt" "$agent" "$tmp/state.json" "${1:-}" "$report" "$root" "$gate" "$answered" <<'PY'
import json, os, re, sys, time
projects, wt, agent, state_path, mode, report, root, gate, answered = sys.argv[1:10]

def slug(p): return re.sub(r'[^A-Za-z0-9]', '-', p)

def title_of(path):
    # the last agent-name / custom-title in the file's first 1 MiB or last
    # 256 KiB (Claude Code writes it again each turn), so a long transcript
    # isn't read whole
    t = None
    with open(path, 'rb') as f:
        size = f.seek(0, 2)
        chunks = []
        f.seek(0); chunks.append(f.read(1 << 20))
        if size > 1 << 20:
            f.seek(max(1 << 20, size - (1 << 18))); chunks.append(f.read())
    for chunk in chunks:
        for line in chunk.splitlines():
            if b'"agent-name"' in line or b'"custom-title"' in line:
                try: o = json.loads(line)
                except Exception: continue
                t = o.get('agentName') or o.get('customTitle') or t
    return t

def find():
    dirs = []
    if wt:
        for p in (wt, os.path.realpath(wt)):
            d = os.path.join(projects, slug(p))
            if os.path.isdir(d) and d not in dirs: dirs.append(d)
    elif os.path.isdir(projects):
        # no worktree (a parked worker): this repo's worktrees, else every
        # project; recent files only
        names = os.listdir(projects)
        mine = [d for d in names if root and d.startswith(slug(root))]
        return newest(mine) or newest(names)
    return newest(dirs)

def newest(dirs):
    best = None
    for d in dirs:
        d = os.path.join(projects, d)
        if not os.path.isdir(d): continue
        for n in os.listdir(d):
            if not n.endswith('.jsonl'): continue
            path = os.path.join(d, n)
            if not wt and time.time() - os.path.getmtime(path) > 14 * 86400: continue
            t = title_of(path) or ''
            if t == agent or t.startswith(agent + ' ') or t.startswith(agent + ':'):
                m = os.path.getmtime(path)
                if best is None or m > best[0]: best = (m, path)
    return best[1] if best else None

try:
    st = json.load(open(state_path))
except Exception:
    st = {}
path = st.get('path')
if not path or not os.path.exists(path):
    path = find()
    if not path:
        print('none'); sys.exit()
    st = {'path': path, 'off': 0, 'tools': {}, 'started': [], 'bg': [],
          'last': '', 'reply': ''}
started, bg = set(st['started']), set(st['bg'])
tools = st['tools']  # calls with no result yet: id -> [name, input, message id]
# a background start, by the tool it came from: at the start of its result, so
# a command that prints these words doesn't count
bg_re = {
    'Bash': re.compile(r'(?:Command running in background with ID: |Command [^\n]{0,200}moved to the background \(ID: )([A-Za-z0-9_-]+)'),
    'Monitor': re.compile(r'Monitor started \(task ([A-Za-z0-9_-]+)'),
    'Agent': re.compile(r'Async agent launched[\s\S]*?agentId: ([A-Za-z0-9_-]+)'),
}
stop_re = re.compile(r'Successfully stopped task: ([A-Za-z0-9_-]+)')
# a job's last notification: a status, or a Monitor's expiry, which has none
note_re = re.compile(r'<task-id>([A-Za-z0-9_-]+)</task-id>(?:(?!<task-id>)[\s\S])*?(?:<status>(?:completed|failed|killed|stopped)</status>|\[Monitor expired)')

def turn_ended():
    # no call outlives its turn, even one cut off with no result
    st['last'] = 'rest'
    tools.clear(); started.clear()

def text_of(c):
    if isinstance(c, str): return c
    if isinstance(c, list):
        return '\n'.join(text_of(x.get('content') if x.get('type') == 'tool_result' else x.get('text', ''))
                         for x in c if isinstance(x, dict))
    return ''

with open(path, 'rb') as f:
    f.seek(st['off'])
    data = f.read()
# keep a partly written last line for the next sample
cut = data.rfind(b'\n') + 1
st['off'] += cut
for raw in data[:cut].splitlines():
    if not (b'"assistant"' in raw or b'"user"' in raw or b'call-started' in raw
            or b'task-notification' in raw):
        continue
    try: o = json.loads(raw)
    except Exception: continue
    t = o.get('type')
    if t == 'call-started':
        if o.get('toolUseId'): started.add(o['toolUseId'])
        continue
    if t == 'queue-operation':
        bg.difference_update(note_re.findall(str(o.get('content', ''))))
        continue
    m = o.get('message')
    if t not in ('assistant', 'user') or not isinstance(m, dict) or o.get('isSidechain'):
        continue
    c = m.get('content')
    if t == 'assistant':
        # a new message means the calls of earlier ones are over, answered or
        # not: a question answered by message never gets a result
        for i in [i for i in tools if tools[i][2] != m.get('id')]: del tools[i]
        for x in c if isinstance(c, list) else []:
            if isinstance(x, dict) and x.get('type') == 'tool_use':
                tools[x['id']] = [x.get('name', ''), x.get('input', {}), m.get('id')]
        txt = text_of(c).strip()
        if txt: st['reply'] = txt
        if m.get('stop_reason') in (None, 'tool_use', 'pause_turn'):
            st['last'] = 'working'
        else:
            turn_ended()
            st['turns'] = st.get('turns', 0) + 1
    else:
        # a message from another session (commander's) is a prompt too
        if o.get('isMeta') and (o.get('origin') or {}).get('kind') not in ('peer', 'auto-continuation'): continue
        s = text_of(c)
        for x in c if isinstance(c, list) else []:
            if isinstance(x, dict) and x.get('type') == 'tool_result':
                name = tools.pop(x.get('tool_use_id'), [''])[0]
                started.discard(x.get('tool_use_id'))
                res = text_of(x.get('content')).lstrip()
                hit = bg_re[name].match(res) if name in bg_re else None
                if hit: bg.add(hit.group(1))
                if name == 'TaskStop':  # it sends no task-notification
                    bg.difference_update(stop_re.findall(res))
        bg.difference_update(note_re.findall(s))
        if s.lstrip().startswith('[Request interrupted'):
            turn_ended()
        elif s.lstrip().startswith('<command-name>'):
            st['before_cmd'] = st['last']; st['last'] = 'working'
        elif s.lstrip().startswith('<local-command-stdout>'):
            # a local command (/model): no turn follows it
            st['last'] = st.pop('before_cmd', st['last'])
        else:
            st['last'] = 'working'
            if not any(isinstance(x, dict) and x.get('type') == 'tool_result' for x in c if isinstance(c, list)):
                st['reply'] = ''  # a new prompt: the last reply answered another
st['started'], st['bg'] = sorted(started), sorted(bg)
# the call at the head of the queue, and since when: the one a prompt is for
head = next((i for i in tools if i not in started), None)
if head != st.get('head'): st['head'], st['head_since'] = head, time.time()
gated = head and head != answered and tools[head][0] != 'Agent' and not any(i in started for i in tools) and (
    tools[head][0] in ('AskUserQuestion', 'ExitPlanMode') or time.time() - st['head_since'] >= float(gate))
json.dump(st, open(state_path, 'w'))
if gated:
    print('gate', tools[head][0] or 'tool')
elif head:
    print('working')
elif st['last'] == 'rest' and st['reply'].strip().strip('`.').lower() == 'standby':
    # a standby worker not briefed yet: not at rest from any stage
    print('working')
elif st['last'] == 'rest':
    print('shell %d' % len(bg) if bg else 'rest')
else:
    print('working')
if mode == 'detail':
    if gated:
        name, inp = tools[head][:2]
        print('gate id:', head)
        if name == 'ExitPlanMode' and isinstance(inp, dict) and inp.get('plan'):
            print(inp['plan'])
        else:
            print(json.dumps(inp, indent=1)[:4000])
    else:
        print('\n'.join(st['reply'].splitlines()[-int(report):]))
PY
}

turns() { python3 -c 'import json,sys;print(json.load(open(sys.argv[1])).get("turns",0))' "$tmp/state.json" 2>/dev/null; }
size() { wc -c <"$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["path"])' "$tmp/state.json" 2>/dev/null)" 2>/dev/null | tr -d ' '; }

details() {
  if [ -n "$wt" ] && [ -n "$base" ]; then
    echo "branch: $(git -C "$wt" branch --show-current 2>/dev/null)  head: $(git -C "$wt" rev-parse --short HEAD 2>/dev/null)"
    echo "commits since ${base:0:8}:"
    git -C "$wt" log --oneline "$base"..HEAD 2>/dev/null
  fi
  if [ -n "$wt" ]; then
    echo "uncommitted:"
    git -C "$wt" status --short 2>/dev/null | head -20
  fi
  echo "--- $agent's last reply (last $report lines)"
  transcript detail | tail -n +2
}

start=$(date +%s); gated=0; none=0; rested=0; busy=0; prev=""; turns0=""
since=""; shell_since=""
while :; do
  now=$(date +%s)
  st=$(transcript 2>/dev/null | head -1)
  [ -n "$st" ] || st=none
  if [ "$st" = none ]; then
    none=$((none + 1))
    if [ "$none" -ge 5 ]; then
      echo "ERROR: no transcript titled $agent${wt:+ for $wt} under $projects (5 samples): check the session's title starts with $agent, and python3 is installed"
      exit 0
    fi
  else
    none=0
  fi
  if [ "$parked" = 1 ]; then
    case "$st" in
      working) [ "$rested" = 1 ] && busy=$((busy + 1)) ;;
      none) ;;
      *) rested=1; busy=0 ;;
    esac
    # a turn ended since the first sample counts too: it can start and end
    # between two samples, or be under way already when this starts
    [ "$st" = none ] || turns0=${turns0:-$(turns)}
    if [ "$busy" -ge 2 ] || { [ -n "$turns0" ] && [ "$(turns)" -gt "$turns0" ]; }; then
      echo "RESUMED: $agent is working again after being parked"
      details; exit 0
    fi
  else
    case "$st" in
      gate\ *)
        gated=$((gated + 1)); since=""; shell_since=""
        if [ "$gated" -ge 2 ]; then
          echo "BLOCKED: $agent is at a gate (${st#gate })"
          transcript detail | tail -n +2
          exit 0
        fi ;;
      rest|shell\ *)
        gated=0
        cur=$(size)
        if [ "$cur" != "$prev" ]; then
          since=$now; shell_since=""
        elif [ "$st" != rest ]; then
          since=$now; shell_since=${shell_since:-$now}
        else
          shell_since=""; since=${since:-$now}
        fi
        prev="$cur"
        if [ -z "$shell_since" ] && [ $((now - since)) -ge "$quiet" ]; then
          echo "IDLE: $agent (turn ended, no background job, transcript unchanged for $((now - since))s) - at rest, not a completion: read its reply"
          details; exit 0
        fi
        if [ -n "$shell_since" ] && [ $((now - shell_since)) -ge "$shell_quiet" ]; then
          echo "IDLE-WITH-SHELL: $agent idle for $((now - shell_since))s with ${st#shell } background job(s) running - read its reply: kept server or long job (re-arm)"
          details; exit 0
        fi ;;
      *) gated=0; since=""; shell_since=""; prev="" ;;
    esac
  fi
  if [ "$max" -gt 0 ] && [ $((now - start)) -ge "$max" ]; then
    echo "TIMEOUT: $agent still $st after ${max}s - re-arm this watcher"
    details | tail -15; exit 0
  fi
  sleep "$every"
done
