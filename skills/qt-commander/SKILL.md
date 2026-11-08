---
name: qt-commander
description: Drive quick-ticket tickets through the team's board with worker agents - one worktree per ticket, a fresh agent per stage (implement, review, QA), plan gates surfaced to the human, explicit hand-offs, then push and open the merge request. Use for "/qt-commander T-4 T-7", "/qt-commander auto", "run these tickets", "work the queue", or orchestrating several agents on the board. Runs workers through a pluggable backend (Herdr today).
---

# qt-commander

`/qt-commander T-4 T-7 [with QA] [fully auto] [backend: <name>] [impl: <model> <effort>]` takes hand-picked tickets from the
board to open merge requests, in **the repo this session runs in**.
`/qt-commander auto [max N] [labels a:b,...]` keeps up to N tickets moving from
the ready queue instead (*Auto mode*). You spawn, brief, watch and gate.
**Workers do the work; you never do.** You judge plans against the code and run
the terminal gate, so run this session on a strong model (e.g. Opus, high).

- **The board is the config.** The pipeline comes from `describe_workspace`; the
  team's choices are the *Team rules* below. This installed copy is the team's:
  edit it.
- **All work goes through you, and you hold the leases.** You claim each ticket
  before anything is spawned for it, keep its lease alive, and make every status
  move. Workers never claim, advance or release: they do one stage and report.
- **quick-ticket holds the state.** Your leases show what's in flight. Workers
  comment their own decisions and outcomes; you comment only what they can't
  know (approved plans, gate answers, why a ticket was sent back, close-out).
  Nothing is written to disk.
- **Workers run through a pluggable backend** (*Backends* below). This file is
  the workflow and is the same for every backend; `backends/<name>.md` beside it
  says how to do each step with that tool. Read it before the first dispatch.

## Team rules (customise here)

This is where a team tailors the skill: the install prompt drafts these rows from
the board and the repo, and an upgrade merge keeps them.

| Rule | Default |
|---|---|
| Stage skills (status name → skill) | `*review*` → `/qt-review-loop` · `*qa*` → `/qt-qa` |
| QA runs for | label `qa:required`, "with QA" on the command, or the label for UI-visible changes (e.g. `area:web`) |
| Active column | the first active status with no stage skill (e.g. `in_progress`); `none` keeps tickets in the ready status while worked |
| Implement | Opus, medium |
| QA | Opus, high |
| Review | reviewer passes on Opus, xhigh; the worker applying fixes at the Implement setting |
| Conflict resolution | Opus, high |
| Merge request | as the repo's CLAUDE.md / README says |

**Models are always explicit.** Start every worker with both the model and the
effort from these rows. Never rely on the session default: an agent started
without them gets whatever its user last picked in `/model`.
- **Per run:** `impl: <model> <effort>` on the command overrides Implement.
- **Hard ticket** (a wide refactor, a tricky design): you may raise Implement's
  effort for it. Say so in the plan-gate summary, so the human sees it before
  work starts.
- **Per person:** someone who can't or won't use these (say, no Opus on their
  plan) states their own in their user-level CLAUDE.md, which wins over the rows.

## The pipeline

From `describe_workspace`:

- **Ready status** (e.g. `todo`): the implementation queue.
- **Active column** (team rule; default: the first active status with no stage
  skill, e.g. `in_progress`): where implementation happens. After claiming from
  ready, advance into it and claim it again there, so the board shows the ticket
  in progress. With `none` (or no such status), the ticket stays in ready and
  your lease shows the work.
- **Stages**: active statuses that match a stage skill (e.g. `in_review`,
  `in_qa`). Any other active status is skipped by hand-offs.
- **End**: the first done status. You `complete` at close-out.

A ticket's route is impl → each review-type stage → QA (if routed) → close-out.
QA goes after review so it probes the code that ships, review's fixes included.
**No QA status on the board** (the default board has none)? QA still runs: the
ticket stays in the review status, under your lease, while the QA worker works.
A team that wants QA visible adds an active status after review (e.g. `in_qa`).
**Every move is your explicit `advance`/`complete`**; nothing moves on claim.

## Leases

- **Claim before you spawn**: `claim_next(status: <the ticket's status>, ids: ["T-n"], ttl_seconds: 1800)`.
  A refusal says why (leased by someone else, blocked, a container): report it and
  don't start that ticket.
- **Keep them alive**: `heartbeat(T-n, ttl_seconds: 1800)` every lease you hold
  **each time you wake**. Always pass the ttl: without it a heartbeat resets the
  lease to the 300 s default.
  The backend's **watch** wakes you at least every half lease, so a lease only
  lapses if you're gone. Then the ticket stays, unleased, in the column it was
  in (the ready status, the Active column or a stage), and recovery picks it up
  (*Waiting*).
- **Hand off between stages** in two calls (none when the next stage runs in the
  same status, as QA does on a board without a QA status: keep the lease): `advance(T-n, to: "<next stage>")`
  (it releases the lease), then claim it again from that stage. If that claim is
  refused, someone else took the ticket in between: report it, don't fight over it.
- **Send work back** (changes requested, QA found what it couldn't fix, a red
  gate): comment why, then `advance(T-n, to: "<ready status>")`. The ticket is
  back in the queue and no longer yours.

## Backends

A backend is how workers get a place to run and how you talk to them. Herdr is the
only one implemented so far, and more are coming. The workflow below uses only
these operations, so a new backend is one more `backends/<name>.md` that
implements them, with no change to this file:

| Operation | What it must do |
|---|---|
| **workspace** | Create a worktree for a ticket's branch from a given base in this repo, and return its path. |
| **start** | Start a named worker agent in that worktree with a permission mode (plan or auto), a model and an effort. Verify it really started, in that directory. |
| **send** | Deliver a brief to a worker without blocking on it. |
| **watch** | Run as a background job and wake you when the worker has *finished*, is *blocked* at a gate, or has *gone*, and in any case at least every half lease (so you can heartbeat). Never poll from your own turns. |
| **gate** | Show a blocked worker's gate (plan dialog, question, permission prompt), and answer it: approve, approve with feedback, or pick options. |
| **stop** | Exit a worker and close its place, after the next stage's place exists. |
| **list** | Live workers and their directories, for recovery. |
| **teardown** | Remove a ticket's worktree and keep its branch. |

**Choosing** is per person, not per team, so it isn't a team rule. Each
`backends/<name>.md` opens with its preconditions (Herdr: `HERDR_ENV` is `1`). Use
the backend whose preconditions hold in this session. If several hold, ask which.
If none hold, stop and list the backends that exist. `backend: <name>` on the
command overrides detection. Someone who always wants a particular one says so in
their own user-level CLAUDE.md, never in the repo.

## 1. Intake

- `get_plan` for the picked ids. Order them by `depends_on`. A dependency outside
  the pick that isn't done: **report it**, don't skip silently. A container (open
  children): list its claimable children and ask.
- `get_ticket` each, `fields: "+body,+comments"`. A ticket with no clear "Done
  when", or one already leased: ask before starting.
- Claim the picked tickets that can start now (*Leases*). One that waits on another
  picked ticket is claimed when any `advance` or `complete` of yours lists it in
  `unblocked` (on a board that marks review `satisfies_deps`, that's the advance
  into review).
- Note `git status` of this checkout. You never touch it beyond `git fetch`.

## 2. Per ticket: worktree and implement

1. `git fetch origin --prune`, then **workspace**: a worktree for branch
   `t-<n>-<slug>` from `origin/<default branch>`. Check that its HEAD equals the
   base you just fetched (an existing branch keeps its own HEAD; bring it up to
   date first). Record **`START`**, the literal SHA.
   - **A dependency not merged yet** (done at close-out before the human merges,
     or only past a `satisfies_deps` stage): its code isn't on the default branch. Base this ticket on
     the dependency's branch instead and stack its merge request on that branch,
     saying so in the merge request and at the plan gate. Never build a
     dependent without the code it depends on.
2. Bootstrap the worktree as the repo's CLAUDE.md / README says (installs,
   generated files), or tell the worker to.
3. **start** the impl worker (`impl-t<n>`) **in plan mode**, **send** its brief
   (below), and **watch** it.
4. **Plan gate.** When it blocks at the plan dialog, read the plan file it names,
   **and open the files it touches**. Then surface to the human: what the plan gets
   wrong about the code, what it leaves undecided, what it doesn't know from the
   ticket's comments, and your recommendation. Prefer the simpler solution; a new
   component for a rare trigger needs a reason why a small guard can't do it.
   - On approval: answer the dialog, then post the plan to the ticket as a comment
     headed `Plan (approved by <who>)`. A re-dispatched worker builds from it.
   - With changes: dismiss, send the feedback, re-arm, review the revision.

## 3. Review, then QA (only when routed)

When a worker reports, read its outcome (its report and its comment on the
ticket) and check its commits are on the branch. Then you decide:

- **Stage passed:** hand off to the next stage (*Leases*), **start** the next
  stage's fresh worker in the same worktree, and only then **stop** the finished
  one. A worker left alive keeps committing behind the next stage. After the last
  stage, go to close-out.
- **Stage failed** (review hit its cap with 🔴 open, QA found breakage it couldn't
  fix): send it back (*Leases*), **stop** the worker, tear down, and report.

- Review brief: `/qt-review-loop T-n <START>`, plus "run each reviewer pass on
  <Review model and effort>". Start the review worker itself at the Implement
  setting: the effort goes into finding defects, not into typing fixes.
- QA brief: `/qt-qa T-n`, BASE = `START`. Provenance only; never your hunches
  about where bugs are. QA's own fixes are small and come with a test; your
  terminal gate checks them.

## Briefs

A worker starts with zero context. Every brief carries:

- the ticket id ("read it yourself, with its comments");
- **"I hold this ticket's lease and move it on the board. Don't claim,
  heartbeat, advance, complete or release it. Comment on the ticket yourself:
  any decision, blocker or spec change the next stage must know, as it happens,
  and one outcome comment when your stage is done. Then report: passed, or
  failed and why."**;
- the worktree path, the branch and **`START`** (literal SHA);
- "follow the repo's CLAUDE.md / AGENTS.md; run its checks; commit with its
  conventions";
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

After each **send**, **watch** the worker: a background job that wakes you when it
finishes, blocks at a gate or goes away. **On every wake, heartbeat your leases
first.** **Re-watch after every interaction** with a worker. Don't loop on
`wait_for_changes` from your own turns: each call costs a turn, and it can't see a
plan gate.

**While a gate waits for the human**, nothing else wakes you, so keep a background
timer of your harness running (about 14 minutes for a 30-minute lease, never
`&`). On each wake, heartbeat and re-arm it, until the gate is answered.

**After a restart or compaction**, rebuild state before anything else:
`query_tickets` on the ready status, the Active column and the stage statuses
(`fields: "+lease"`),
plus the backend's **list** (live workers and their worktrees). Heartbeat what you
still hold. An unleased ticket there with a worktree of yours is one whose lease
lapsed: claim it again from the column it's in. A live worker carries on; with
none, re-dispatch that stage. In a status that review and QA share, the outcome
comments say which stage the ticket reached.

## 4. Close-out (run it, don't ask)

Per ticket, after the last stage reports:

1. **Terminal gate**: the worktree is clean, `git log START..HEAD` matches what the
   workers reported, the repo's fast checks pass **when you run them**, and each
   e2e result was on the final tip (or is reported as not run). Review's cap hit
   with 🔴 open is red.
2. **Red**: send it back (*Leases*), stop and report.
3. **Green**: `git fetch`, rebase onto the fresh base (conflicts: hand them to a
   worker, never resolve by taking one side wholesale), re-run the fast checks,
   `git push -u origin <branch>`, and open the merge request the repo's way.
4. `complete(T-n)` with **one** close-out comment holding only what no worker
   knows: the merge request, what your terminal gate ran (with counts), and
   anything left open. The workers' own comments already carry their commits,
   findings, 🔧 and 📋; don't restate them.
5. **stop** any remaining workers, then **teardown**. **The branch survives.**
6. **Report**: per ticket, the merge request, the counts, what wasn't run, what
   you answered under `fully auto`.

## Auto mode

`auto` replaces hand-picking with a queue. Everything else (pipeline, briefs,
gates, close-out) is the same per ticket.

- **Slots:** up to N tickets in flight (default 5). Propose fewer if the repo's
  dev server or e2e lane can't run twice at once.
- **Filling a slot:** `query_tickets(ready: true, order: "priority", labels)`,
  skip ids in flight and ids you've passed over this run, and claim the top one
  (`claim_next(ids: [...], ttl_seconds: 1800)`). Then intake and *Per ticket* as
  usual. A ticket that turns out not to be startable (unclear "Done when"):
  comment why, `release` it, add it to your passed-over list, and fill the slot
  again. Without that list you'd claim the same ticket straight back.
- **A slot frees** when its ticket finishes close-out or goes back to the ready
  status. A ticket you sent back goes on the passed-over list too: it needs a
  human's look before another attempt, not an immediate retry. Each worker's **watch** is what wakes you to refill; stay in this one
  session rather than re-invoking the skill.
- **Gates queue.** When several workers wait at gates, surface them to the human
  one at a time, most urgent ticket first. While any gate waits, start no new
  tickets, but keep the running ones going.
- **Stop** when the queue is empty (finish what's in flight), when the human says
  so, or when only blocked tickets remain (report what blocks them).
- **Exit summary:** completed (with merge requests), sent back, failed, not
  started, each with ticket ids.

## Gates stop; close-out doesn't

A gate is a choice about what gets built: a plan dialog, a worker's question, an
ambiguity at intake. **Surface it with your recommendation and wait.**
`fully auto` (that exact phrase only) means take the recommended option and report
afterwards.

**Always ask, even under `fully auto`:** merging; anything destructive outside the
worktrees; filing tickets other than the workers' 📋 drafts; schema changes that
reach a shared or live database.

## Don't

- Wrap this in an outer loop. The review loop is where the value converges.
- Do a stage's work yourself, or advance a ticket whose stage didn't pass.
- Hold a lease on a ticket nothing is working on: release it.
- Push without fetching and rebasing first.
