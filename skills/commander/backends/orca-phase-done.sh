#!/usr/bin/env bash
# orca-phase-done.sh: has this Orca worker agent come to rest, or stopped at
# a gate? Rest is never a completion: a stage reports by its outcome comment on
# the board (watch.sh wakes on it). At rest without one, the worker has a plan
# or question in a plain reply, stopped without its outcome, or is waiting.
#
# Run it as a background job of your agent harness (never `&`): it exits with
# one line saying what happened, then details.
#
# The worker is the terminal whose title is the agent's name (`orca terminal
# rename` pins it). The handle is looked up on every sample, because Orca
# issues new ones when it restarts. Three calls a sample, about 0.4 s:
#   orca terminal list   title -> handle, and whether an agent runs in it
#   orca terminal show   agentWait: a prompt waiting for input, from the
#                        agent's hooks or read off the screen (Codex's plan
#                        menu, a trust or update prompt)
#   orca worktree ps     the agent's state (working, waiting, done), from the
#                        hooks Orca installs in each agent
#
# What Orca's state alone gets wrong:
#   - `done` shows between turns, so it must hold for --quiet seconds.
#   - a turn that dies on an API error can stay `working` for good. A working
#     agent repaints several times a second, so `working` with no output for
#     --stall seconds, on 2 samples, is at rest.
#   - Codex 0.179 has two gates Orca does not report: its plan menu reads as
#     `done`, and a question it queued without waiting for the answer
#     (request_user_input_async) as `working`, for good. So a Codex worker
#     also has the bottom of its screen checked, one more call a sample.
#   - a background job reads as `working` with the main agent `done` (Claude
#     Code), or as plain `done` with a count in the footer (Codex, OpenCode).
#
# Orca keeps 8000 characters of a reply, and a full-screen TUI shows one
# screenful, so a long plan is not whole in either. Codex and OpenCode workers
# give their plan that way: it is read from the Codex session file or the
# OpenCode API instead. (Claude Code names its plan file in the dialog.)
#
# Outcomes (first line):
#   IDLE             at rest; prints commits since --base and the last reply
#   BLOCKED          a gate on 2 consecutive samples; prints the plan at a Codex
#                    plan menu, then the screen
#   IDLE-WITH-SHELL  the turn ended --shell-quiet seconds ago with a
#                    background job still running: a kept server or a long job
#   TIMEOUT          --max seconds passed (never with --max 0); still working (re-arm)
#   GONE             no terminal of that name, or no agent in it (2 samples)
#   ERROR            orca couldn't be read for 5 samples, or several live
#                    agents have that name
#
# --parked: the worker is parked, waiting on the human's decision. At rest or
# at a gate is expected, so IDLE, BLOCKED and IDLE-WITH-SHELL don't fire;
# it exits only with GONE, ERROR, TIMEOUT or
#   RESUMED          seen not working, then working on 2 consecutive samples:
#                    a message reached it. A worker still working when this
#                    starts must come to rest first.
#
# usage: orca-phase-done.sh <agent> [--worktree PATH --base SHA] [--parked]
#                      [--interval 5] [--quiet 20] [--stall 120]
#                      [--shell-quiet 600] [--max 840] [--report 200]
#
# Without --worktree (watch.sh's --parked passes none), the name is looked up
# in every Orca workspace on this machine.
# --max defaults to 840 s, under half of commander's 1800 s lease; --max 0
# means no clock. --shell-quiet must stay under --max.
exec python3 -u -c '
import glob, json, os, re, subprocess, sys, time

USAGE = "usage: orca-phase-done.sh <agent> [--worktree PATH --base SHA] [--parked] [--interval S] [--quiet S] [--stall S] [--shell-quiet S] [--max S] [--report N]"
args = sys.argv[1:]
if not args or args[0].startswith("--"):
    print(USAGE, file=sys.stderr); sys.exit(2)
agent = args.pop(0)
opt = {"worktree": "", "base": "", "interval": 5, "quiet": 20, "stall": 120, "shell-quiet": 600, "max": 840, "report": 200}
parked = False
while args:
    a = args.pop(0)
    k = a[2:]
    if a == "--parked":
        parked = True
    elif a.startswith("--") and k in opt and args:
        v = args.pop(0)
        opt[k] = v if k in ("worktree", "base") else int(v)
    else:
        print("unknown argument: " + a, file=sys.stderr); sys.exit(2)
wt, base = opt["worktree"].rstrip("/"), opt["base"]

CODEX_GATE = re.compile(r"Implement this plan\?|shift\+← to answer")
# Orca cuts lastAssistantMessage at 8000 characters.
REPLY_CAP = 7990
SHELLS = re.compile(r"\b[0-9]+ (shells?|monitors?|background (terminals?|tasks?))([ ,·]|$)")

def orca(*cmd):
    """One orca call: its result object, or None when it failed."""
    try:
        p = subprocess.run(["orca", *cmd, "--json"], stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=30)
        r = json.loads(p.stdout.decode("utf-8", "replace"))
        return r["result"] if r.get("ok") else None
    except Exception:
        return None

def git(*cmd):
    p = subprocess.run(["git", "-C", wt, *cmd], stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)
    return p.stdout.decode("utf-8", "replace").rstrip("\n")

def screen(handle):
    """The non-blank lines on screen, or None when the read failed."""
    r = orca("terminal", "read", "--terminal", handle, "--screen")
    if r is None:
        return None
    return [l for l in (r.get("terminal") or {}).get("tail") or [] if re.search(r"[^\s│┃]", l)]

def codex_reply(cwd):
    """The last reply of the newest Codex session in cwd. A subagent, such as
    the reviewer behind --approve-for-me, has a session there too: not that."""
    home = os.environ.get("CODEX_HOME") or os.path.expanduser("~/.codex")
    files = glob.glob(os.path.join(home, "sessions/*/*/*/rollout-*.jsonl"))
    for f in sorted(files, key=os.path.getmtime, reverse=True)[:50]:
        said = ""
        with open(f, errors="replace") as lines:
            meta = json.loads(next(lines, "{}")).get("payload", {})
            if meta.get("cwd") != cwd or "subagent" in (meta.get("source") or ""):
                continue
            for line in lines:
                p = json.loads(line).get("payload") or {} if "assistant" in line else {}
                if p.get("type") == "message" and p.get("role") == "assistant":
                    said = "\n".join(c.get("text") or "" for c in p.get("content") or []) or said
        return said
    return ""

def opencode_reply(cwd):
    """The last reply of the OpenCode session titled with the agent name in cwd."""
    def api(path):
        p = subprocess.run(["opencode", "api", "get", path], stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=30)
        return json.loads(p.stdout.decode("utf-8", "replace"))["data"]
    here = [s for s in api("/api/session") if (s.get("location") or {}).get("directory") == cwd]
    here = [s for s in here if s.get("title") == agent] or here
    for m in api("/api/session/%s/message" % here[0]["id"]) if here else []:
        said = "\n".join(c.get("text") or "" for c in m.get("content") or [] if c.get("type") == "text").strip()
        if m.get("type") == "assistant" and said:
            return said
    return ""

def whole_reply(info):
    """The last reply, from the agent itself where Orca may have cut it."""
    try:
        said = {"codex": codex_reply, "opencode": opencode_reply}[info["kind"]](info["cwd"])
    except Exception:
        said = ""
    return said or info["reply"]

silent_from = None  # when a terminal with no output time was first seen

def sample():
    """The worker now: (state, info). States: unknown, ambiguous, gone, gate,
    working, shell, stalled, rest."""
    r = orca("terminal", "list", "--limit", "1000")
    if r is None:
        return "unknown", {}
    named = [t for t in r["terminals"] if t.get("title") == agent and t.get("connected")
             and (not wt or t.get("worktreePath") == wt)]
    live = [t for t in named if t.get("agentIdentity")]
    if len(live) > 1:
        return "ambiguous", {"where": [t.get("worktreePath") for t in live]}
    if not live:
        return "gone", {"shell": bool(named)}
    t = live[0]
    shown, ps = orca("terminal", "show", "--terminal", t["handle"]), orca("worktree", "ps", "--limit", "1000")
    if shown is None or ps is None:
        return "unknown", {}
    t = shown["terminal"]
    key = "%s:%s" % (t.get("tabId"), t.get("leafId"))
    row = next((g for w in ps["worktrees"] for g in w.get("agents") or [] if g.get("paneKey") == key), {})
    st = row.get("state")
    info = {"handle": t["handle"], "orca": st or "no state", "since": row.get("stateStartedAt"),
            "reply": row.get("lastAssistantMessage") or "", "kind": t.get("agentIdentity"), "cwd": t.get("worktreePath")}
    wait = t.get("agentWait")
    if wait or st == "waiting":
        info["gate"] = row.get("toolName") if st == "waiting" else None
        info["gate"] = info["gate"] or (wait or {}).get("reason") or "a prompt"
        return "gate", info
    if t.get("agentIdentity") == "codex":
        shown = screen(t["handle"])
        if shown is None:
            return "unknown", {}
        asks = next((m.group(0) for m in map(CODEX_GATE.search, shown[-12:]) if m), None)
        if asks:
            info["gate"] = "plan menu" if asks.startswith("Implement") else "a queued question"
            return "gate", info
    global silent_from
    last = t.get("lastOutputAt")
    silent_from = None if last else silent_from or time.time()
    silent = time.time() - (last / 1000 if last else silent_from)
    info["last"], info["silent"] = last, int(silent)
    if st == "done":
        return "rest", info
    if st == "working" and (row.get("mainAgent") or {}).get("state") == "done":
        return "shell", info
    # working, or no state at all (no turn yet, or Orca has no hooks in it)
    if silent >= (opt["stall"] if st else opt["quiet"]):
        return "stalled", info
    return "working", info

def details(info, lines):
    if wt:
        print("branch: %s  head: %s" % (git("branch", "--show-current"), git("rev-parse", "--short", "HEAD")))
        if base:
            print("commits since %s:" % base[:8])
            log = git("log", "--oneline", base + "..HEAD")
            if log: print(log)
        print("uncommitted:")
        dirty = git("status", "--short").splitlines()[:20]
        if dirty: print("\n".join(dirty))
    reply = info.get("reply") is not None and whole_reply(info)
    if reply and not info.get("died"):
        print("--- the last reply of %s (last %d lines)" % (agent, lines))
        said = reply.splitlines()
        print("\n".join(said[-lines:]))
        if len(said) > lines == opt["report"]:
            print("--- NOT THE WHOLE REPLY: it has %d lines; run this again with --report %d" % (len(said), len(said)))
        if reply == info["reply"] and len(reply) >= REPLY_CAP:
            print("--- NOT THE WHOLE REPLY: Orca cut it; read the end in the session transcript of the agent")
    elif info.get("handle"):
        print("--- the screen of %s" % agent)
        print("\n".join((screen(info["handle"]) or ["(could not be read)"])[-lines:]))

def finish(line, info=None, lines=None):
    print(line)
    if info is not None:
        details(info, lines or opt["report"])
    sys.exit(0)

start = time.time()
count = {"unknown": 0, "ambiguous": 0, "gone": 0, "gate": 0}
rested, busy, stalled, last = False, 0, 0, None
rest_since = rest_key = shell_since = None
while True:
    st, info = sample()
    now = time.time()
    for k in count:
        count[k] = count[k] + 1 if st == k else 0
    if count["unknown"] >= 5:
        finish("ERROR: cannot read %s from orca (5 samples): check `orca status`" % agent)
    if count["ambiguous"] >= 2:
        finish("ERROR: several live agents are titled %s: %s" % (agent, ", ".join(info["where"])))
    if count["gone"] >= 2:
        finish("GONE: %s" % ("no agent runs in the terminal titled %s any more" % agent if info["shell"]
                             else "no live terminal is titled %s" % agent))
    # A working agent repaints all the time; one repaint (a resized tab) is not work.
    moved = info.get("last") != last
    if st in ("working", "stalled", "rest", "shell"):
        last = info["last"]
        stalled = 0 if st != "stalled" else 1 if moved else stalled + 1
    if parked:
        if st == "working":
            busy = busy + 1 if rested and moved else 0
        elif st in ("gate", "rest", "shell", "stalled"):
            rested, busy = True, 0
        if busy >= 2:
            finish("RESUMED: %s is working again after being parked" % agent, info)
    else:
        if count["gate"] >= 2:
            print("BLOCKED: %s is at a gate (%s)" % (agent, info["gate"]))
            if info["gate"] == "plan menu":
                print("--- the plan\n%s\n--- the screen" % (whole_reply(info) or "(could not be read: the screen may show only its end)"))
            print("\n".join((screen(info["handle"]) or ["(the screen could not be read)"])[-80:]))
            sys.exit(0)
        if stalled >= 2:
            finish("IDLE: %s (orca: %s, but no output for %ds) - at rest, not a completion: read the pane, its turn may have died on an error"
                   % (agent, info["orca"], info["silent"]), dict(info, died=True))
        if st in ("rest", "shell") and rest_key != info["since"]:  # another turn ended
            rest_since = shell_since = None
            rest_key = info["since"]
        if st == "rest":
            rest_since = rest_since or now
            if now - rest_since >= opt["quiet"]:
                shown = screen(info["handle"])
                if shown is None:
                    st = "unknown"  # a job may be running: look again
                elif any(SHELLS.search(l) for l in shown[-4:]):
                    st = "shell"
                else:
                    finish("IDLE: %s (done for %ds, no background job) - at rest, not a completion: read its reply" % (agent, now - rest_since), info)
        elif st != "unknown":
            rest_since = None
        if st == "shell":
            shell_since = shell_since or now
            if now - shell_since >= opt["shell-quiet"]:
                finish("IDLE-WITH-SHELL: the turn of %s ended with a background job still running after %ds - read its reply: kept server or long job (re-arm)" % (agent, now - shell_since), info)
        elif st in ("working", "gate", "gone"):
            shell_since = None
    if opt["max"] > 0 and now - start >= opt["max"]:
        finish("TIMEOUT: %s still %s after %ds - re-arm this watcher" % (agent, st, opt["max"]), info, 15)
    time.sleep(opt["interval"])
' "$@"
