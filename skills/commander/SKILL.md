---
name: commander
description: Drive cutie tickets through the team's board with worker agents - one worktree per ticket, a fresh agent per stage (implement, review, QA), plan gates reviewed by the human or, under `auto`, decided by commander, explicit hand-offs, then push and open the merge request. Use for "commander T-4 T-7", "commander auto", "run these tickets", "work the queue", or orchestrating several agents on the board. Runs workers through a pluggable backend (Herdr, Orca or Claude Desktop).
---

# commander

`commander T-4 T-7 [with QA] [backend: <name>] [workers: <kind>] [impl: <model> <effort>]` takes hand-picked tickets from the
board to open merge requests, in **the repo this session runs in**. Their plan
gates go to the human with your recommendation.
`commander auto T-4 T-7` runs them deciding their gates yourself (*Gates*).
`commander auto [max N] [labels a:b,...] [with plan review]` keeps up to N
tickets moving from the ready queue instead (*Auto mode*), deciding their gates;
`with plan review` sends its plan gates to the human. You spawn, brief, watch
and gate. **Workers do the work; you never do.** You judge plans against the
code, decide or surface each gate, and run the terminal gate, so run this
session on a strong model at high effort.

The skills named here (`skill`, review-loop, qa, mr-review, pair, setup)
come from the cutie MCP server, as this one does. A host may prefix them
with the server's name, the same prefix as this skill's own name (Claude Code:
`cutie:review-loop`).

- **The board is the config.** The pipeline comes from `describe_workspace`; the
  team's choices are the *Team rules* below, as the repo's `CUTIE.md`
  overrides them.
- **All work goes through you, and you hold the leases.** You claim each ticket
  before anything is spawned for it, keep its lease alive, and make every status
  move. Workers never claim, advance or release: they do one stage and report.
- **cutie holds the state.** Your leases show what's in flight. Workers
  comment their own decisions and outcomes; you comment only what they can't
  know (approved plans, gate answers, why a ticket was sent back, close-out),
  never with an `outcome` (a worker's stage result). Nothing is written to disk.
- **Workers run through a pluggable backend** (*Backends* below). This file is
  the workflow and is the same for every backend; `backends/<name>.md` beside it
  says how to do each step with that tool, and `agents/<kind>.md` says how to
  drive each kind of worker agent (*Worker agents*). Read both before the first
  dispatch.

## Team rules (defaults)

Read the team's overrides first, highest first: `CUTIE.local.md` (personal,
gitignored), then `CUTIE.md` (the team's, drafted by the setup skill), both at
the root of your checkout, then team rules in the repo's instruction file
(AGENTS.md, CLAUDE.md). A *Team rules* row overrides the row of the same name
in every lower source and here (a model row overrides its *model matrix* row).

| Rule | Default |
|---|---|
| Stage skills (status name → skill) | `*review*` → review-loop · `*qa*` → qa |
| QA runs for | label `qa:required`, "with QA" on the command, or the label for UI-visible changes (e.g. `area:web`) |
| Active column | the first active status with no stage skill (e.g. `in_progress`); `none` keeps tickets in the ready status while worked |
| Complete on merge | off: close-out completes the ticket. On: close-out leaves it in the status of its last stage, unleased, for the team's post-merge CI job (`qt done --merged`) to complete |
| Outside comments: exclude | `me`: your own comments and your workers' (they share your token) are never relayed |
| Worktree setup | `none`: workers bootstrap as the repo's instruction file / README says |
| Merge request | as the repo's instruction file / README says |
| Merge request review | `none`: close-out ends once the merge request is open. Otherwise the review bot and how to start, wait for, read, reply to and resolve its review, and read CI: close-out runs an mr-review worker |

The model rows — Implement, QA, Review, Conflict resolution — are the *model
matrix*, one value per stage and agent. Each worker takes its own agent's
column; a team overriding a row needs only the agents its workers run on. The
review worker runs every pass and every fix in its own session.

| Stage | Claude Code | OpenCode | Codex |
|---|---|---|---|
| Implement | Opus, medium | DeepSeek V4.1 Flash 1017, high | GPT-6.1 Sol, medium |
| QA | Opus, high | Kimi K3.1 Pro, high | GPT-6.1 Sol, high |
| Review | Opus, xhigh | GLM 5.3, high | GPT-6.1 Sol, xhigh |
| Conflict resolution | Opus, high | GLM 5.3, high | GPT-6.1 Sol, high |

**Models are always explicit.** Start every worker with both the model and the
effort from these rows, the way its agent adapter says. Never rely on a session
default: a worker started without them runs on whatever its agent last used.
- **Per run:** `impl: <model> <effort>` on the command overrides Implement.
- **Hard ticket** (a wide refactor, a tricky design): you may raise Implement's
  effort for it. Say so at the plan gate and in the plan comment.
- **Per person:** someone who can't or won't use these (say, no Opus on their
  plan) states their own in their user-level instruction file, which wins over
  the rows.

## The pipeline

From `describe_workspace`:

- **Ready status** (e.g. `todo`): the implementation queue.
- **Active column** (team rule; default: the first active status with no stage
  skill, e.g. `in_progress`): where implementation happens. You move each ticket
  there before its impl worker starts (*Per ticket*, step 3), so the board shows
  it in progress. With `none` (or no such status), the ticket stays in ready and
  your lease shows the work.
- **Stages**: active statuses that match a stage skill (e.g. `in_review`,
  `in_qa`). Any other active status is skipped by hand-offs.
- **End**: the first done status. At close-out you `complete`, unless
  *Complete on merge* is on: then you release the ticket in the status of its last stage,
  and the team's post-merge CI job (`qt done --merged`) completes it, so
  dependents unblock only once the code is on the default branch.

A ticket's route is impl → each review-type stage → QA (if routed) → close-out.
QA goes after review so it probes the code that ships, review's fixes included.
**No QA status on the board** (the default board has none)? QA still runs: the
ticket stays in the review status, under your lease, while the QA worker works.
A team that wants QA visible adds an active status after review (e.g. `in_qa`).
**Every move is your explicit `advance`/`complete`**; nothing moves on claim.

## Leases

- **Claim before you spawn**: `claim(ids: ["T-n"], ttl_seconds: 1800)` (it claims the ticket in whatever status it sits).
  A refusal says why (leased by someone else, blocked, a container): report it and
  don't start that ticket.
- **Keep them alive** with `watch.sh` (*Waiting*): while it runs it renews every
  lease you hold, by the 1800 s each was claimed with, so you never heartbeat
  by hand. A lease only lapses if you're gone (the job dies with your session).
  Then the ticket stays, unleased, in the column it was in (the ready status,
  the Active column or a stage), and recovery picks it up (*Waiting*).
- **Hand off between stages** in one call (none when the next stage runs in the
  same status, as QA does on a board without a QA status: keep the lease):
  `advance(T-n, to: "<next stage>", hold: true)` moves the ticket and keeps your
  lease in the new status, so no one can take it in between. If it's refused,
  you no longer hold the ticket: report it, don't fight over it.
- **Send work back** (changes requested, QA found what it couldn't fix, a red
  gate): comment why, then `advance(T-n, to: "<ready status>")`. The ticket is
  back in the queue and no longer yours.

## Backends

A backend is how workers get a place to run and how you talk to them. Herdr,
Orca and Claude Desktop (`claude-desktop`) are implemented. The workflow below uses only
these operations, so a new backend is one more `backends/<name>.md` that
implements them, with no change to this file (where a backend's doc says it
overrides a step here, it wins):

| Operation | What it must do |
|---|---|
| **workspace** | Create a worktree for a ticket's branch from a given base in this repo, and return its path. |
| **start** | Start a named worker agent in that worktree, in plan or auto mode, with a model and an effort, as its agent adapter says. Verify it really started, in that directory and that mode. |
| **send** | Deliver a brief to a worker without blocking on it. |
| **watch** | A script `backends/<name>-phase-done.sh <agent> --worktree PATH --base SHA --max S` that exits with one line starting `IDLE` (at rest: never a completion, which only an outcome comment reports), `BLOCKED` (at a gate), `GONE`, `ERROR` or `TIMEOUT` (at `--max`; `--max 0` means no clock, so never), plus any outcome the backend documents, then details. With `--parked` it waits for a parked worker to start working again: `RESUMED`, `GONE`, `ERROR` or `TIMEOUT`. Never polls from your turns. You don't run it yourself: `watch.sh` runs one per live worker. |
| **gate** | Show a blocked worker's gate (plan gate, question, permission prompt), and answer it with the keys its agent adapter gives: approve, approve with feedback, or pick options. A backend may route a gate differently (Claude Desktop: the worker replies with its plan, and you switch its mode once it is approved); its doc says how. |
| **stop** | Exit a worker and close its place, after the next stage's place exists. |
| **list** | Live workers and their directories, for recovery. |
| **teardown** | Remove a ticket's worktree and keep its branch. |

**Choosing** is per person, not per team, so it isn't a team rule. Each
`backends/<name>.md` opens with its preconditions, led by the variable that
detects it (Herdr: `HERDR_ENV` is `1`; Orca: `ORCA_TERMINAL_HANDLE` is set). Use
the backend whose preconditions hold in this session. If several hold, ask which.
If none hold, stop and list the backends that exist. `backend: <name>` on the
command overrides detection. Someone who always wants a particular one says so in
their own user-level instruction file, never in the repo.

## Worker agents

The backend gives a worker a place to run; the **agent** is what runs there.
Workers run on the same agent as you (you know which one you are) unless the
command says `workers: <kind>`. Each agent has an adapter beside this file,
`agents/<kind>.md`. It says how to:

- start the agent in plan or auto mode with an explicit model and effort, and
  verify both before the brief;
- recognise its gates and answer them, including approving a plan and moving
  the worker from planning to building;
- exit it;
- which instruction file it reads, and how it loads a stage skill.

A new agent is one more adapter, with no change to this file or the backends.
Below, *the repo's instruction file* means the one your agents read
(CLAUDE.md, AGENTS.md).

## 1. Intake

- Load the `skill` skill before your first board action: it has the
  board's conventions for writing, planning and overlapping tickets.
- Check the scripts before the first `watch.sh` (*Waiting*).
- `get_plan(id)` for each picked id (it takes one). Order them by `depends_on`. A dependency outside
  the pick that isn't done: **report it**, don't skip silently. A container (open
  children): list its claimable children; which to run is a gate (*Gates*).
- `get_ticket` each, `fields: "+body,+comments"`. A ticket with no clear "Done
  when", or one already leased: a gate before starting (*Gates*).
- Claim the picked tickets that can start now (*Leases*). One that waits on another
  picked ticket is claimed when any `advance` or `complete` of yours lists it in
  `unblocked` (on a board that marks review `satisfies_deps`, that's the advance
  into review).
- **Back from pairing** you didn't start (a human's own `pair T-12`; one you
  started comes back through step 3 of `pairing.md`): a ticket in a review stage whose latest
  outcome comment names `Review BASE`. Claim it there, use its existing worktree,
  take that BASE as `START`, and begin at *Review*. A ticket in the ready status
  with a kept prototype branch starts at implement on that branch, with `START` =
  `git merge-base` of the branch and `origin/<default branch>`, so review covers the
  prototype too.
- Note `git status` of this checkout. You never touch it beyond `git fetch`.

## 2. Per ticket: worktree and implement

1. `git fetch origin --prune`, then **workspace**: a worktree for branch
   `<id>-<slug>`, the ticket id lowercased (`t-12-fix-login`,
   `crm-3-csv-export`: the form `qt` reads a ticket from), from
   `origin/<default branch>`. Check that its HEAD equals the base you just
   fetched (an existing branch keeps its own HEAD; bring it up to date first).
   Record **`START`**, the literal SHA.
   - **A dependency not merged yet** (past a `satisfies_deps` stage, or done at
     close-out before the human merges with *Complete on merge* off; with it on,
     a dependency is done only once merged): its code isn't on the default branch. Base this ticket on
     the dependency's branch instead and stack its merge request on that branch,
     saying so in the merge request and at the plan gate. Never build a
     dependent without the code it depends on.
2. **Set up the worktree** with the team rule's *Worktree setup*: run that
   command in the new worktree as a background job of your harness, and start
   the first worker only after it exits 0. Every stage shares this worktree, so
   it runs once per ticket. A failure stops the ticket: report it with the last
   lines of its output. With `none`, tell the worker to bootstrap as the repo's
   instruction file / README says.
   - A good setup command installs what a fresh checkout lacks (gitignored
     dependencies, generated files), is idempotent and safe to rerun in an
     existing worktree, and is quiet on success, so its output means something.
3. **Move it to the Active column** (skip with `none`):
   `advance(T-n, to: "<Active column>", hold: true)` (*Leases*); `watch.sh`
   keeps running. Check the status of the `lease` it returns is the Active
   column before you go on.
4. **start** the impl worker (`impl-<id>`: the id lowercased without its
   dash, `impl-t12`, `impl-crm3`) **in its agent's real plan mode**, verified
   as the adapter says: "plan first" in a brief is not a gate. **send** its
   brief (below), and re-arm `watch.sh` with it as a `--worker` (*Waiting*).
5. **Plan gate.** When it blocks at the plan gate (or, where the backend
   says so, replies with its plan), read the plan it presents (a plan file it
   names, the plan in the gate, or its reply), **and open the files it
   touches**. Judge what the plan gets wrong about the code, what it leaves
   undecided and what it doesn't know from the ticket's comments. Prefer the
   simpler solution; a new component for a rare trigger needs a reason why a
   small guard can't do it. Each user-visible question the plan settles,
   ruling it out of scope included, is a **call**. Who answers depends on the
   form (*Gates*):
   - **You decide** (`auto`, without `with plan review`): a plan that does what
     the ticket asks is approved, with your feedback when it gets the code wrong
     (approve with feedback) and its basic questions answered. Post it as a
     comment headed `Plan (approved by commander)`, your feedback, answers and
     calls after it. What needs a human (*Gates*) goes to them instead.
   - **To the human** (no `auto`, or `with plan review`): your judgement, the
     plan's calls and your recommendation. On approval, post it headed
     `Plan (approved by <who>)`, its calls after it.
   - Then approve at the gate as the adapter says (on some agents that includes
     switching the worker to build mode, and verifying it). A re-dispatched
     worker builds from the plan comment.
   - With changes: dismiss, send the feedback, re-arm, review the revision. Two
     rounds that don't converge go to the human.
   - A plan that finds the work already done (*Gates*: the human's): on their
     yes, comment the evidence, `complete` it with no push or PR, and tear down.

## 3. Review, then QA (only when routed)

A worker reports with its outcome comment (`OUTCOME`): read it and its
report, and check its commits are on the branch. When implement reports, also
judge the built change's size and spread (`git diff --stat START..HEAD`)
against the ticket and the approved plan, as you judged the plan: work nobody
asked for (a refactor, an extra feature, a speculative option) goes back to
the worker to cut before review, or to the human when it can't be cut. Then
you decide:

- **Stage passed:** hand off to the next stage (*Leases*), **start** the next
  stage's fresh worker in the same worktree, and only then **stop** the finished
  one. A worker left alive keeps committing behind the next stage. After the last
  stage, go to close-out.
- **Stage failed** (review hit its cap with 🔴 open, QA found breakage it couldn't
  fix): send it back (*Leases*), **stop** the worker, tear down, and report.

- Review brief: "Use the review-loop skill from the cutie MCP server:
  review T-n against base `<START>`." Start the review worker
  (`rev-<id>`, `rev-t12`) at the Review setting. It is fresh against the implementation (it never saw it being
  built) and runs the whole loop, reviews and fixes, in its own session.
- QA brief: "Use the qa skill from the cutie MCP server: QA T-n,
  BASE `<START>`", to a worker named `qa-<id>`
  (`qa-t12`) at the QA setting. Provenance only; never your hunches
  about where bugs are. QA's own fixes are small and come with a test; your
  terminal gate checks them.

## Briefs

A worker starts with zero context. Every brief carries:

- the ticket id ("read it yourself, with its comments");
- **"I hold this ticket's lease and move it on the board. Don't claim,
  heartbeat, advance, complete or release it. Comment on the ticket yourself:
  any decision, blocker or spec change the next stage must know, as it happens,
  and, last (after your final commit), one outcome comment with `outcome`
  `passed` or `failed`. Then report: passed, or failed and why. (The approved
  plan is already on the ticket: I post it, so you don't.)"**;
- "If your change overlaps another active ticket, comment on that ticket
  yourself (the `skill` skill's step 4) and mention it in your report.";
- the worktree path, the branch and **`START`** (literal SHA);
- "follow the repo's instruction file; run its checks; commit with its
  conventions";
- the stage skill and the `skill` skill by name, in words ("use the
  `skill` skill from the cutie MCP server"), as the adapter says;
- "do not push, merge or open a merge request";
- **minimal change**: "change only what this ticket needs. A defect you didn't
  cause: fix it only if trivial (🔧, its own commit, at most 3), otherwise report it
  as a 📋 draft with a plain-language abstract";
- the process rules (below), verbatim;
- impl only: "plan first; after approval build, run the checks, commit, and
  report the commits and the test counts". Put the build and commit steps in
  the opening brief, or the approved plan ends as uncommitted work.

Withhold your hypotheses about where bugs are. Give a known failure its whole
mechanism, not just its name.

**Process rules** (paste into every brief, verbatim):

> Start anything long-lived as a background job of your harness. Never `&`, `nohup`
> or `( ... & )`. Stop what you started through the harness that started it, or by
> the pid you captured at spawn. Never signal a process by pattern (`pkill -f`,
> `pgrep -f | xargs kill`): every checkout's dev server has the same command line,
> so a pattern kill takes them all. Never stop or reuse a server or container you
> didn't start; if a port you need is taken, report it.

## Waiting

You wait on **one** background job of your harness at a time, `watch.sh`
(never `&`), run from the local copy of this skill's scripts in
`$CUTIE_SCRIPTS`. A harness's shell calls (background jobs above all) don't keep
variables between calls, so set it in the same command:

```bash
CUTIE_SCRIPTS="${XDG_DATA_HOME:-$HOME/.local/share}/cutie/commander"
bash "$CUTIE_SCRIPTS/watch.sh" --ids <every ticket you hold, comma-separated: T-1,T-2> --since H [--exclude-actor me] \
  [--backend <name> --worker <agent> <worktree> <START>... --parked <agent>...]
```

**Check the scripts** once per session, before the first run: in
`$CUTIE_SCRIPTS`, run `sha256sum -c --quiet` (macOS: `shasum -a 256 -c --quiet`)
on the text of `scripts.sha256` beside this file, fed on stdin. Any failure, or
no `$CUTIE_SCRIPTS`: the copy is missing or stale (say, after a server
upgrade). Refresh it yourself with the setup skill's *commander's scripts*
section, tell the human in one line what you refreshed, and carry on. Stop and
report only if it still fails.

`--backend` is the one you chose (*Backends*); `watch.sh` itself knows no backend.

It renews every lease in `--ids` while it runs, wakes you on an outside comment
or anyone's outcome comment on them, runs the backend's **watch** per `--worker`,
and exits on the first with one line, then details, then `next: --since N`:

| First line | Do |
|---|---|
| `OUTCOME <event>` | a stage's result: the worker's report (*3. Review, then QA*), whoever posted it |
| `WORKER <agent> <outcome>` | the backend's outcome table (BLOCKED → **gate**, GONE, ...). `IDLE` is at rest with no outcome comment, never a completion. Read its pane: a plan or question in a plain reply is a **gate**; stopped without its outcome comment: **send** it "Post your outcome comment, with `outcome`"; waiting on something (a bot, CI): re-arm it as `--parked` (not `hitl`: on its `RESUMED`, re-arm it as `--worker`) |
| `COMMENT <event>` | *Outside comments* |
| `LEASE-LOST <id>: <why>` | someone else has it or it moved: stop that ticket's worker, report it, don't fight over it |
| `TIMEOUT` | nothing happened in `--max` (by default 45 minutes while a `--worker` works, inside Claude Code's one-hour prompt cache, and no clock when none does), or your harness ended the job at its cap. Re-arm from the same `--since`: its first renewal reports any lease that lapsed meanwhile. A second in a row with no worker working means you're waiting on the human (below) |
| `ERROR <what>` | fix (qt down, bad args), then re-arm |

- **Re-arm after every wake** with every ticket you still hold and every live
  worker, from `--since` = the `next` it printed (after handling a comment,
  that's your new `H`). A worker blocked at a gate is left out until you've
  answered it (the leases are still renewed); a parked one goes in as
  `--parked` (*Parking and the liaison*).
- **Waiting on the human** with no worker working (none armed as `--worker`,
  only gates they hold or `--parked`): keep `watch.sh` armed with no `--max`
  (then it has no clock), keep the lease, and end your turn. It wakes you only
  on an event; their reply comes as a message. Say once what you're waiting on;
  a quiet wake gets no new status. A harness clock you can't avoid (a cap on
  jobs, polling) stays inside its prompt-cache lifetime (Claude Code's: an hour).
- **Stop the running `watch.sh` before you complete, release, or advance
  without `hold`**, then re-arm: it would report the lease you just gave up
  as lost. A hold-advance keeps your lease, so `watch.sh` keeps renewing it.
- Don't loop on `wait_for_changes` from your own turns: each call costs a turn,
  and it can't see a plan gate.

**After a restart or compaction**, rebuild state before anything else:
`query_tickets` on the ready status, the Active column and the stage statuses
(`fields: "+lease"`),
plus the backend's **list** (live workers and their worktrees). Heartbeat what you
still hold, then arm `watch.sh`. An unleased ticket there with a worktree of yours is one whose lease
lapsed: claim it again from the column it's in. A live worker carries on; with
none, re-dispatch that stage. One labelled `hitl` is parked (*Inbox*). With *Complete on merge* on, an unleased ticket
in a stage status with no worktree of yours and a close-out comment is waiting
for its merge, not lapsed: leave it. In a status that review and QA share, the outcome
comments say which stage the ticket reached.

## Outside comments

Other people's comments on your tickets wake you as `COMMENT` (`--exclude-actor
me` drops your own side's, never an outcome; the team rule *Outside comments:
exclude* says what to drop). On the first, read `outside-comments.md` beside
this file: how to judge one and relay it to the worker.

- **Keep a handled-through cursor `H`:** the `--since` you arm `watch.sh` with.
  The first time, take the `cursor` that `wait_for_changes()` returns at once
  with no arguments. After every wake, `H` = the `next: --since N` it printed.
  Comments are only delivered after `H`, so re-arming never drops or repeats one.
- **No `qt` CLI** (MCP only): `watch.sh` can't run. Fall back to the backend's
  phase-done watcher in `$CUTIE_SCRIPTS` per worker with `--max 840` (no `--hold`, so you
  wake to renew: under half the 1800 s lease, inside Claude Code's hour-long prompt cache), and on every wake
  `heartbeat` each lease and call
  `wait_for_changes(since, types: ["comment.added", "comment.outcome"], ids, exclude_actors: ["me"], wait_seconds: 1)`
  (drop `exclude_actors` if the rule is none), keeping its cursor.
- **`cursor_reset`:** re-read the live tickets' comments, then start the job
  again without `--since`.

## 4. Close-out (run it, don't ask)

Per ticket, after the last stage reports:

1. **Terminal gate**: the worktree is clean, `git log START..HEAD` matches what the
   workers reported, the repo's fast checks pass **when you run them**, and each
   e2e result was on the final tip (or is reported as not run). Review's cap hit
   with 🔴 open is red.
2. **Red**: send it back (*Leases*), stop and report.
3. **Green**: `git fetch`, rebase onto the fresh base (conflicts: hand them to a
   worker, never resolve by taking one side wholesale), re-run the fast checks,
   `git push -u origin <branch>`, and open the merge request the repo's way (one
   already open for the branch, as after pairing, updates with the push). Its
   description lists, under *Calls made*, the calls you made on the human's
   behalf (plan feedback, answered questions, the plans' calls, judgement
   calls), from your comments on the ticket. Record
   it on the ticket in the same step: `update_ticket(T-n, add_links: [{type: "mr",
   url: "<its URL>"}])` (a no-op when the link is already there).
4. **Merge request review** (skip with `none`): **start** `mrr-<id>` (`mrr-t12`) as a
   review worker (auto mode, the Review setting) in the worktree, then **stop** the last stage's worker. Brief:
   "Use the mr-review skill from the cutie MCP server: answer the review on
   <its URL> for T-n", with *Briefs*' items, but "push only to `<branch>`; never
   force-push, merge or open a merge request" for "do not push". Arm it as
   `--worker`. On its outcome, passed (ready) or failed (not ready), check its
   commits are on `origin/<branch>`, and go on.
5. `add_comment` once, then `complete(T-n)`; with *Complete on merge* on,
   `release(T-n)` instead, leaving it in the status of its last stage for the post-merge
   job. The comment holds only what no worker
   knows: what your terminal gate ran (with counts), and
   anything left open. The workers' own comments already carry their commits,
   findings, 🔧 and 📋; don't restate them.
6. **stop** any remaining workers, then **teardown**. **The branch survives.**
7. **Report**: per ticket, the merge request (awaiting merge, when released; ready or not, and why, after step 4), the counts, what wasn't run, the
   calls you made on the human's behalf. For a change people will see, offer to start
   a pairing session on it before merge (*Pairing*).

## Pairing

The pair skill is an implement stage the human steers turn by turn in the live
app, in an agent they talk to directly. Offer it:

- **at close-out**, for a change people will see, so the human can adjust it
  hands-on before merge;
- **at intake or the plan gate**, when a ticket names a problem (often UI)
  without a clear solution, as an alternative to approving a plan.

When the human takes it up, read `pairing.md` beside this file and follow it.
You keep the lease and make every move; the pairing agent reports back to your
address, and isn't watched as a worker.

## Auto mode

`commander auto` without ids replaces hand-picking with a queue. Everything
else (pipeline, briefs, gates, close-out) is the same per ticket.

- **Slots:** up to N tickets in flight (default 5). Propose fewer if the repo's
  dev server or e2e lane can't run twice at once.
- **Filling a slot:** `query_tickets(ready: true, order: "priority", labels,
  assignee: "me,-")`, skip ids in flight and ids you've passed over this run, and claim the top one
  (`claim(ids: ["T-n"], ttl_seconds: 1800)`; if it's refused, take the next). Then intake and *Per ticket* as
  usual. A ticket that turns out not to be startable (unclear "Done when"):
  comment why, `release` it, add it to your passed-over list, and fill the slot
  again. Without that list you'd claim the same ticket straight back.
- **Only yours or nobody's.** Auto never claims a ticket assigned to another
  principal: `assignee: "me,-"` keeps the queue to tickets assigned to you
  (`me` is your token's principal, which your workers share) or unassigned.
  Hand-picked ids are taken as named, whoever they're assigned to.
- **A slot frees** when its ticket finishes close-out or goes back to the ready
  status. A ticket you sent back goes on the passed-over list too: it needs a
  human's look before another attempt, not an immediate retry. `watch.sh` (one job, every live worker) is what wakes you to refill; stay in this one
  session rather than re-invoking the skill.
- **Gates don't hold the queue.** A ticket waiting on the human waits alone;
  the other slots keep running and refilling. A parked one frees its slot.
- **Stop** when the queue is empty (finish what's in flight), when the human says
  so, or when only blocked tickets remain (report what blocks them).
- **Exit summary:** completed (with merge requests), sent back, failed, not
  started, each with ticket ids, and parked (*Inbox*).

## Gates

A gate is a choice about what gets built: a plan gate, a worker's question, an
ambiguity at intake.

- **Under `auto`** (with or without ids) you decide it from the ticket, its
  comments and the code, by step 5's bar, except plan gates under `with plan
  review`. Make reversible calls and record them (on the ticket, then in the
  merge request): the merge request is the human's checkpoint.
- **Without `auto`**, every gate goes to the human with your recommendation.
- **Always to the human**, in every form:
  - a product decision the ticket, its comments and the code don't settle,
    where the options differ in what users get (not how it's coded) and a
    wrong call would waste the build;
  - a change to user data that can't be undone (a deletion, a migration that
    rewrites it); money, privacy, security or legal policy; a new external
    service, its credentials, or anything that costs money;
  - a plan far more complex than the ticket implies (a new subsystem,
    dependency, schema redesign or abstraction): prefer the simple solution;
  - a ticket that rests on something false or that the system doesn't have,
    whose work is already done, or can't be done well within its scope;
  - a worker's question you can't answer from those sources; plan revisions
    that don't converge after two rounds; merging; anything destructive
    outside the worktrees; filing tickets other than the workers' 📋 drafts;
    schema changes that reach a shared or live database.
- **Never block the session on the human.** An escalation (a gate on that
  list, at intake or with a worker at it) parks its tickets and opens a
  liaison where the human decides (*Parking and the liaison*). Any other gate
  for the human: re-arm `watch.sh` without that worker first, then send a
  plain message (ticket, question, options, your recommendation), never a
  blocking question form. On their answer, answer the gate, comment it, and
  re-arm with the worker.

## Parking and the liaison

An **escalation** (a gate on *Gates*' "always to the human" list, caught at
intake or with a worker waiting at it) parks its tickets. Other gates for the
human (the plan reviews they asked for) wait at the gate, as *Gates* says.

A **parked** ticket (HITL-gated) keeps its worktree, its worker and the
worker's session, if it has them yet; you keep its lease (`watch.sh` renews
it), it carries the `hitl` label, and its slot is free. A **liaison** is a
session where the human makes the decision, started with your context. It
needs two backend operations beyond *Backends*' table: **open** (an agent in a
new place in your own workspace) and **notify** (tell the human).
`backends/<name>.md` has them under *Park and liaison*.

### Park

1. **Which tickets**: every ticket the decision changes. One whose worker is
   still working parks when it next stops.
2. **Cap**: in auto, at most N parked (the slot count). Past it, the escalation
   waits at its gate like any other gate.
   - **Caught at intake** (no worker yet): claim the ticket if you haven't
     (*Leases*); it stays in its status. It counts against this cap, not a
     slot. Steps 3 and 4 don't apply.
3. **The worker waits as it is.** At a gate or at rest it already waits for
   input: send it nothing. At rest with a server it started still running (its
   pane lists a shell): ask it to stop what it started and wait for the human's
   decision, then park it once it is at rest again.
4. **Its session id**, so a lost worker can be resumed: its agent adapter says
   where to find it.
5. **Mark it**: `update_ticket(T-n, add_labels: ["hitl"])`, and one comment:
   `Parked (hitl): <the question, one line> · liaison hitl-<id> · worker <agent>, session <id>`
   (the worker part only when it has one).
6. **Open the liaison** (below), one per escalation, named after its first
   ticket (`hitl-t9`), and **notify** the human.
7. **Re-arm** `watch.sh` with the worker as `--parked <agent>` instead of
   `--worker` (a ticket parked at intake is only in `--ids`). In auto its slot
   is free: fill it.

### Open the liaison

Start it at your own model and effort, as a fork of your own session when
your agent can fork (its adapter says how). An agent that can't fork gets a
fresh session, briefed with your written analysis: the question, the options
and your recommendation, each ticket's worktree, worker and plan comment where
it has them, and your address.

Your **address** is where the liaison sends you the decision (the backend's
*Park and liaison* says what it is). A fork made mid-turn inherits your
pending request, unanswered, and may act on it. Its first prompt sets it
straight:

> You are a fork of the commander's session, made to be the liaison for
> <T-9, T-11>. The request above this message was the commander's and is
> already handled. You no longer command: leases, statuses, labels, the
> queue, `watch.sh` and starting or stopping workers stay with the
> commander. Your only job is this decision: <the question>, which you ask
> the human with your question tool. Follow *Liaison* under the commander
> skill's *Parking and the liaison*. The commander's address: <your
> address>.

### Liaison

You are the liaison: the human decides with you.

1. Find what the options rest on: the tickets, the code, and the parked
   workers' panes and worktrees (a ticket parked at intake has neither). You
   may ask a worker a question: a prompt at rest, or at a gate the way its
   adapter answers a gate with changes.
2. Give the human a short plain-text summary of what you found, then ask with
   your agent's question tool (its adapter names it), one question per
   decision: the options and what each means for users, your recommended one
   first, and their own answer as free text. When they answer in free text,
   talk it through and ask again until they pick.
3. Once decided, post `Decision (by <who>): <the decision>` on each ticket,
   **then** relay the decision to each worker in the same way, **then** send
   the commander `Decision posted on T-n (comment N)` at its address (the
   backend's **send**). The comment comes first: it is how the commander tells
   a decision from a question.
4. Exit as your agent adapter says. The commander closes your place.

### On `RESUMED`, or the liaison's message

`WORKER <agent> RESUMED`: a message reached a parked worker.
`Decision posted on T-n (comment N)`: the liaison's message, which can arrive
while `watch.sh` runs; stop that job, act, then re-arm from the same `--since`.
Read the ticket's comments since the park comment. A ticket no longer labelled
`hitl` was already handled.

- **A `Decision (by …)` comment**: the decision is in. Remove the label
  (`update_ticket(T-n, remove_labels: ["hitl"])`) and re-arm with the worker as
  a normal `--worker`; in auto it takes the next free slot. A worker parked at
  its plan gate revises and comes back BLOCKED: *Per ticket* step 5, as usual.
- **Parked at intake**: remove the label and start the ticket as usual (*Per
  ticket*; in auto, in the next free slot, before the queue), with
  `Decided before work began (comment N): <the decision>` in the implement
  brief.
- **None** (on `RESUMED`): it is answering the liaison's question. Re-arm it
  as `--parked`.

Once every ticket of the escalation is unparked and the liaison has exited,
close its place.

**Before every re-arm** while a ticket is parked, look for a decision no
watcher saw: one a worker took while `watch.sh` was down (you were handling
another wake), or was still working on when you re-armed it.
`wait_for_changes(since: <the --since you last armed watch.sh with>, ids: <the parked tickets>, types: ["comment.added"], wait_seconds: 1)`
returns their comments since, your liaison's included. Act on a
`Decision (by …)` there as above.

**`GONE` while parked**: start the worker again in its worktree from its
session (its adapter's resume), under the same name, and re-arm it as
`--parked`.

### Inbox

Every status you give the human, and the exit summary, lists each parked
ticket on its own line: `T-9 · hitl-t9 · <the one-line question>`.

A parked ticket is in flight. With only parked tickets left, you are waiting
on the human (*Waiting*) for the liaisons; the inbox lines say what's waiting.

**After a restart**, a ticket of yours labelled `hitl` is parked. Read its
comments since the park comment: a `Decision (by …)` there is acted on as in
*On `RESUMED`*; otherwise re-arm its worker as `--parked` (one parked at intake
has none: keep it in `--ids`). The backend's **list** shows its liaison, if
still open.

## Don't

- Wrap this in an outer loop. The review loop is where the value converges.
- Do a stage's work yourself, or advance a ticket whose stage didn't pass.
- Hold a lease on a ticket nothing is working on: release it.
- Push without fetching and rebasing first.
