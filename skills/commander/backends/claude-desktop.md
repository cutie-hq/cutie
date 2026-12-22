# commander backend: Claude Desktop

Implements commander's backend operations with the session tools of Claude
Desktop's Code tab: each worker is a Claude Code session the app shows
nested under yours, working in the ticket's worktree.

**Preconditions:** this session runs in Claude Desktop
(`CLAUDE_CODE_ENTRYPOINT` is `claude-desktop`), its session tools are
available, and `python3` is on the `PATH`. This is how commander detects
Claude Desktop. The tools are `start_session`, `get_session`,
`list_sessions`, `stop_session`, `archive_session`, `unarchive_session`,
`set_session_permission_mode`, and the session tools' `send_message`
(`mcp__ccd_session_mgmt__send_message`, which reports delivery). Load any
that are deferred with one `ToolSearch` before intake.
**Workers are Claude Code only**: `workers: <another kind>` is refused here.

What differs from a terminal backend, and where this doc **overrides**
SKILL.md and `agents/claude.md` (when a worker starts, *Worktree setup*
included; the plan dialog and its keys; the watch on a worker at a gate; the
liaison; a pairing agent's address):

- **Workers start only on the human's turn.** The app lets you start a
  session only on a turn the human typed into your session. A turn that
  `watch.sh`, a side-session event or another session's message woke is
  refused, with or without a worktree. So on the turn that runs the command,
  you **start every worker the run will need, on standby** (*start*), and
  later only brief them by message, which works on any turn.
- **No `auto`**, with or without ticket ids: `commander auto` is refused
  here. Say so, and offer the same tickets without `auto`, or another
  backend. Every gate goes to the human.
- **A plan comes as a reply, and you switch the mode.** A worker's plan dialog
  shows in your window as "Request from <worker>", where the app's auto mode
  may answer it before anyone reads it. So the impl worker plans in plan mode
  and puts its plan in its reply. Once the human approves, and never before,
  you switch it to auto mode and tell it to build (*gate*).
- **There is no CLI.** Only you can call the session tools, so the watcher
  reads each worker's Claude Code transcript instead of a screen.

## The operations

| Operation | Claude Desktop |
|---|---|
| workspace | `git worktree add` under `<repo>/.claude/worktrees/`, at intake |
| start | at intake, on the human's turn: `start_session` for every stage's worker, in its ticket's worktree (`cwd`), on standby |
| send | `send_message` to the worker's session id; the stage's brief is the first one |
| watch | `claude-desktop-phase-done.sh` beside this file, run for you by commander's `watch.sh` from the local copy of its scripts (`$CUTIE_SCRIPTS/backends/`) |
| gate | the plan is the impl worker's reply; on approval, `set_session_permission_mode` to `auto`, then the build brief. A worker's question: the human answers you, and you relay it. A permission prompt: the human's |
| stop | `stop_session` if it's mid-turn, then `archive_session`; refused: leave it at rest |
| list | `list_sessions` (`{"linked": true}` while you are the session that started them) |
| teardown | `git worktree remove` |
| open, notify | no liaison: the human answers in your session (*Park*) |

## workspace

At intake, for every picked ticket you'll run: you make the worktree, not the
app, so every stage shares it and the branch keeps the name `qt` reads a
ticket from (an app-made worktree belongs to one session and gets a prefixed
branch name).

```bash
git fetch origin --prune
root=$(dirname "$(git rev-parse --path-format=absolute --git-common-dir)")   # the main checkout, even from a worktree
git worktree add "$root/.claude/worktrees/t-12-slug" -b t-12-slug origin/<default branch>
git -C "$root/.claude/worktrees/t-12-slug" branch --unset-upstream   # `git push -u` sets the real one
git -C "$root" check-ignore -q .claude/worktrees/x ||
  echo '.claude/worktrees/' >> "$(git rev-parse --git-common-dir)/info/exclude"
```

The last line keeps the worktrees out of the main checkout's `git status`
when the repo doesn't ignore `.claude/` (it stays local, never committed).

- **An existing branch**: `git worktree add <path> t-12-slug`, then read
  `git -C <path> log --oneline -1`.
- **A ticket that waits on another picked ticket** gets its worktree now,
  from the default branch. When it can start, bring it to its real base
  before the first brief: `git -C <path> reset --hard <the dependency's
  branch>` (nothing has touched it yet), and record that as `START`.

**Worktree setup** (the team rule) runs in each worktree as SKILL.md says,
but don't wait for it to start the workers: its exit wakes you on a turn
nobody typed, when a start is refused. Start them all on this turn, and hold
only the ticket's first **brief** until its setup exits 0. A worktree you reset
to a dependency's branch gets it again before the first brief.

Use the absolute path from here on: it is each worker's `cwd` and how the
watcher finds them.

## start

On the turn that runs the command, after intake's claims and the worktrees,
start every worker the run needs, ticket by ticket:

| Worker | Name | Mode | Model row |
|---|---|---|---|
| implement | `impl-t12` | `plan`, `auto` once its plan is approved | Implement |
| review | `rev-t12` | `auto` | Review |
| QA, when routed | `qa-t12` | `auto` | QA |
| merge request review, unless the rule is `none` | `mrr-t12` | `auto` | Review |
| one spare, for conflicts or a re-dispatch | `fix-t12` | `auto` | Conflict resolution |

Each is one `start_session` call:

| Field | Value |
|---|---|
| `initiation` | `"user_asked"`: the human asked you to run these tickets |
| `context` | `"fresh"` |
| `cwd` | the ticket's worktree, absolute |
| `use_worktree` | `false` (the worktree is already there) |
| `name` | the worker's name |
| `title` | the name, a colon, then the ticket and stage: `rev-t12: T-12 review`. **The watcher finds the transcript by it.** |
| `model`, `effort` | the model matrix's values (*Worker agents*) |
| `permission_mode` | from the table |
| `prompt` | "You are `<name>`, the commander's `<stage>` worker for T-12 in this worktree. Don't start on anything yet: reply `standby` and end your turn. Your brief comes later, as a message." |
| `background` | one line: the ticket, and that the commander holds its lease |

- **The app caps model and effort at your own**, and a mode at yours: a
  higher value is lowered or ignored. Check that your session's model,
  effort and mode cover the matrix, and say so if they don't.
- The first start in a new folder may ask the human to **trust the
  workspace**; that worker starts once they do.
- **Verify** each with `get_session` on the returned id: `cwd` is the
  worktree, and `permissionMode`, `model` and `effort` are what you asked
  for. Keep each id: it is the worker's address. A refused start (the turn
  isn't the human's) means you can't start workers in this run: stop and say
  so.
- Brief each ticket's impl worker (*send*) once its *Worktree setup* has exited 0
  (with `none`: in the same turn), and arm `watch.sh` with it as a
  `--worker`.
- A worker you find you need later and have no standby for (a second spare,
  say): ask the human for one reply, and start it on that turn.

## send

`send_message` with the worker's session id, never a blocking wait. Its
result says `delivered`, `queued` (after its current turn) or `unconfirmed`
(don't send again). A stage's first message is its whole brief (SKILL.md's
*Briefs*, plus what *gate* adds); a standby worker takes it as its task.
Then arm `watch.sh` with that worker as `--worker <name> <worktree> <START>`.

## watch

```bash
CUTIE_SCRIPTS="${XDG_DATA_HOME:-$HOME/.local/share}/cutie/commander"
bash "$CUTIE_SCRIPTS/backends/claude-desktop-phase-done.sh" <agent> --worktree <path> --base <START> --max <S>
```

commander's `watch.sh` runs one per `--worker`, per `--gated` (*gate*) and per
`--parked` (with no worktree: the transcript is then found by title, in this
repo's `.claude/worktrees/` first) and prefixes its line with
`WORKER <agent>`. Run `watch.sh` from your checkout. Run it directly only in the no-`qt`-CLI fallback, with
`--max 840`. It samples every 5 s, reading only what the transcript gained.
Arm only briefed workers: a standby one is at rest.

| Outcome | Meaning | Do |
|---|---|---|
| IDLE | the turn ended, no request pending, no background job, transcript unchanged for 20 s (`--quiet`); prints the commits since base and the last reply | read the reply (SKILL.md, *Waiting*): the impl worker's plan is the **gate**; a question in a plain reply too. A usage limit or an API error ends a turn the same way: once it has passed, send the worker "Carry on" |
| BLOCKED | a tool request waiting: a question form or a plan dialog on 2 samples, any other tool (a permission prompt) for 60 s (`--gate`); prints its `gate id` and the request. A read-only command that runs that long looks the same | **gate** |
| IDLE-WITH-SHELL | the turn ended 10 minutes ago with a background job (a command, a Monitor, an agent) still running | read the reply: a kept server or a long job (re-arm) |
| TIMEOUT | still working after `--max` seconds (never with `--max 0`) | check with `list_sessions` that it is still live (a dead one: *Re-dispatch*), then re-arm. A permission prompt inside a worker's subagent also reads as working: ask the human to look at a worker that seems stuck |
| ERROR | no transcript titled `<agent>` for 5 samples | check the session's title starts with the agent name, then re-arm |
| RESUMED | `--parked` only: seen at rest, then working on 2 samples, or a turn ended since it was armed | SKILL.md, *On `RESUMED`* |

There is no `GONE`: a transcript can't show that its session ended, and one
that died mid-turn reads as working. On IDLE or TIMEOUT, or when a worker
seems silent, `list_sessions` says whether it is live.

The app also wakes you when a worker you started ends a turn, but only once
none of them is still working. Treat it as a hint: the watcher is the
signal. Expect one such wake right after the standby starts (their
`standby` replies): nothing to do, re-arm and end your turn. If it wakes you
while `watch.sh` runs, and the worker didn't stop at a question (*gate*), stop
that job, act, then re-arm from the same `--since`.

## gate

**The plan gate.** The impl worker's first brief is *Briefs*' items **except**
its comments (decisions and outcome) and "plan first; after approval
build…", and instead: "Plan in plan mode. When the plan is ready, put all of
it in your reply and end your turn. Don't call ExitPlanMode or ask for
approval any other way. Post no comments: put the decisions you'd post in
your reply, and I post them with the plan. I tell you when it is approved and
you can build." (In plan mode every ticket write is a permission prompt in the
human's window, and it stalls the plan until they answer.) `WORKER impl-t12
IDLE` then carries the plan. The reply is the plan that counts, even when the
worker also saved it to a plan file.

1. **Check that it stayed in plan mode**: the app's auto mode can approve an
   ExitPlanMode nobody read. `get_session` still says `plan`, and the `IDLE`
   output lists no commits and no uncommitted files (beyond any *Worktree
   setup* writes). If not, it built an unapproved plan: `stop_session`, tell
   the human what it changed, and put the worktree back to `START` before it
   builds. The plan itself still goes through step 2.
2. Judge it as *Per ticket* step 5 says, and take it to the human with
   your recommendation. In the same message, ask to archive the ticket's
   workers, by name, as each one finishes ("Approving also lets me archive
   impl-t12, rev-t12, … as they finish"): the app archives a session only with
   the human's agreement (*stop*). They answer in your session; their reply is
   your turn.
   A plan waiting on their approval isn't parked: re-arm `watch.sh` with
   the worker as `--parked` (it keeps the lease) and end your turn. Only
   an escalation parks the ticket (*Park*).
3. **With changes**: stop the running `watch.sh`, `send_message` the feedback
   to the worker, and arm it as `--worker`: it revises, still in plan mode,
   and the new plan comes as `IDLE`.
4. **Approve**: stop the running `watch.sh`, then, in this order:
   1. Post the `Plan (approved by <who>)` comment with the whole plan and its
      calls.
   2. `set_session_permission_mode` the worker to `auto`. The app may show the
      human a card for it. Check with `get_session` that `permissionMode` is
      `auto`. Refused: tell the human, who can switch it in the worker's
      session.
   3. `send_message` the build brief: "Your plan is approved and you are in
      auto mode. Build the approved plan in comment <N> on T-12; don't
      re-plan. Run the checks, commit, and report the commits and the test
      counts.", with what the first brief left out: *Briefs*' comments
      (decisions and outcome).
   4. Arm it as `--worker`.

**Any other gate** (`BLOCKED`) is the human's to answer. When the app's wake
comes first, leave `watch.sh` running: `BLOCKED` follows with the `gate id`.
Re-arm the worker as `--gated <name> <worktree> <START> <gate id>` in place of
`--worker`: that skips the gate you were told about and wakes you on anything
else (`IDLE`, another `BLOCKED`), even if they answered before you re-armed.
From that wake on it is a `--worker` again, or `--gated` with the new id. Then,
by what it is:

- **A question** (`AskUserQuestion`): the app ends the worker's run and holds
  the question, so the worker lists as `idle`. Put the whole question to the
  human here: the options, what each means, your recommendation. When they
  answer you, relay it with `send_message` ("<who>'s answer to your question:
  …. Carry on."), which starts the worker again, and post it as `Decision (by
  <who>): …`. `watch.sh` keeps running. Never answer for them.
- **A permission prompt, or a plan dialog** raised despite the brief: tell
  them which worker asks for what and your recommendation, and that they
  answer it in the app, on the request itself. A message from you isn't their
  approval, so relay nothing.

## stop

A worker that has reported is still live: a message wakes it, and it can keep
committing on a branch that has moved on. Once the next stage is briefed:

1. `stop_session` if it is mid-turn, then `archive_session` with a reason
   (`T-12 implement passed`). Archiving leaves your worktree and branch
   alone: the app cleans up only worktrees it made (`use_worktree: true`),
   whatever `archive_session`'s description says.
2. Confirm with `list_sessions` that it is archived. Archive only with the
   human's agreement, which you ask for at the plan gate: without it auto mode
   refuses. Refused, or they didn't agree: leave the worker at rest, where it does nothing unless
   messaged. Send it nothing more, don't try the next ones, and carry on.
   Your report names every worker left open, for the human to archive in the
   app.

A stage that isn't needed after all (QA dropped, the run stopped): archive
its standby worker the same way.

## Re-dispatch

A worker lost mid-stage: a stopped session resumes when messaged; an
archived one after `unarchive_session`. A worker that can't continue: brief
the spare `fix-t12` with that stage's brief and the dead worker's last
report. With no spare left, ask the human for one reply and start one.

## list

`list_sessions {"linked": true}`: each worker's `name`, `cwd`, `state` and
`permissionMode`. After a restart in a new session they are no longer linked
to you: `list_sessions` with no filter, and match titles by name. Standby
workers that were never briefed are still idle there.

## Park

There is no liaison: opening one is a start, which a watcher-woken turn
can't do. An escalation goes to the human in your own session.

1. Park as SKILL.md's *Park* says (label, comment, `--parked`), with
   `liaison: none (the commander's session)` in the park comment.
2. Ask the human here: the question, the options, your recommendation, and
   what each ticket's worker is waiting on. You are not blocked: re-arm
   `watch.sh` and end your turn.
3. Their reply wakes you as their turn. Post `Decision (by <who>): <the
   decision>` on each ticket, relay it to each parked worker with
   `send_message`, and carry on from SKILL.md's *On `RESUMED`*, with your
   own comment as the decision.

## Pairing

`pairing.md`'s agent is a start: do it on the turn the human takes it up, with
`permission_mode` left out. It gets no **address**: leave that line out of its
brief and tell it to post its outcome comment and send no message. The
`OUTCOME` from `watch.sh` is what wakes you.

## teardown

Archive the ticket's workers, standby ones included (*stop*; ones left open
don't hold up the teardown, as long as none is mid-turn), and check
`git status --short` in the worktree. Then, from the main checkout:

```bash
git worktree remove <path>
```

The branch survives. Never `--force` past files you didn't create. Removing a
worktree whose commits exist nowhere else discards work; ask first.
