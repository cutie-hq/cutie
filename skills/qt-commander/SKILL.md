---
name: qt-commander
description: Drive quick-ticket tickets through the team's board with worker agents - one worktree per ticket, a fresh agent per stage (implement, QA, review), plan gates surfaced to the human, explicit hand-offs, then push and open the merge request. Use for "/qt-commander T-4 T-7", "run these tickets", or orchestrating several agents on the board. Requires Herdr.
---

# qt-commander

`/qt-commander T-4 T-7 [with QA] [fully auto]` takes hand-picked tickets from the
board to open merge requests, in **the repo this session runs in**. You spawn,
brief, watch and gate. **Workers do the work; you never do.**

- **The board is the config.** The pipeline comes from `describe_workspace`; the
  team's choices are the *Team rules* below. This installed copy is the team's:
  edit it.
- **quick-ticket holds the state.** Leases show what's being worked on; comments
  hold decisions, approved plans and outcomes. Nothing is written to disk.
- **The backend is Herdr**, and its mechanics are in `herdr.md` beside this file:
  read it before the first dispatch. If `HERDR_ENV` isn't `1`, stop: other
  backends are not yet supported.

## Team rules (edit these)

| Rule | Default |
|---|---|
| Stage skills (status name → skill) | `*review*` → `/qt-review-loop` · `*qa*` → `/qt-qa` |
| QA runs for | label `qa:required`, "with QA" on the command, or label `area:web` (UI-visible) |
| Doing column | none |
| Models | implement: strongest model, high effort (higher for hard designs); QA, review: strongest, high |
| Merge request | as the repo's CLAUDE.md / README says |

## The pipeline

From `describe_workspace`:

- **Ready status** (e.g. `todo`): the implementation queue. Impl claims here.
- **Stages**: active statuses, in board order, that match a stage skill (e.g.
  `in_qa`, `in_review`). Active statuses with no skill (e.g. `in_progress`) are
  skipped; the lease shows the work.
- **End**: the first done status. You `complete` at close-out.
- **Doing column**, if the team set one: impl claims from ready, advances into it,
  then claims from it (two extra calls).
- No QA status on the board but QA requested? Say so. A team adds one in the board
  settings as an active status before review (e.g. `in_qa`).

A ticket's route is impl → [QA if routed] → each review-type stage → close-out.
**Every move is an explicit `advance`/`complete`**: each brief names its hand-off,
and nothing moves on claim.

## 1. Intake

- `get_plan` for the picked ids. Order them by `depends_on`. A dependency outside
  the pick that isn't done: **report it**, don't skip silently. A container (open
  children): list its claimable children and ask.
- `get_ticket` each, `fields: "+body,+comments"`. A ticket with no clear "Done
  when", or one already leased: ask before starting.
- Note `git status` of this checkout. You never touch it beyond `git fetch`.

## 2. Per ticket: worktree and implement

1. `git fetch origin --prune`, then create a worktree for branch `t-<n>-<slug>` from
   `origin/<default branch>` (`herdr.md`). Check that its HEAD equals the base you
   just fetched. Record **`START`**, the literal SHA.
2. Bootstrap the worktree as the repo's CLAUDE.md / README says (installs,
   generated files), or tell the worker to.
3. Start the impl worker **in plan mode** and send its brief (below). Arm the
   watcher (*Waiting*).
4. **Plan gate.** When it blocks at the plan dialog, read the plan file it names,
   **and open the files it touches**. Then surface to the human: what the plan gets
   wrong about the code, what it leaves undecided, what it doesn't know from the
   ticket's comments, and your recommendation. Prefer the simpler solution; a new
   component for a rare trigger needs a reason why a small guard can't do it.
   - On approval: answer the dialog, then post the plan to the ticket as a comment
     headed `Plan (approved by <who>)`. A re-dispatched worker builds from it.
   - With changes: dismiss, send the feedback, re-arm, review the revision.

## 3. QA (only when routed), then review

When a worker reports, confirm on the board that the ticket moved where its brief
said (`get_ticket`) and that its commits are on the branch. Then **create the next
stage's tab first, close the finished worker's tab**, and dispatch the next stage
in the same worktree with a fresh agent. A worker left alive keeps committing
behind the next stage.

- QA brief: `/qt-qa T-n`, BASE = `START`. Provenance only; never your hunches
  about where bugs are.
- Review brief: `/qt-review-loop T-n <START>`. Review goes last because it re-reviews
  its own fixes.

## Briefs

A worker starts with zero context. Every brief carries:

- the ticket id ("read it yourself") and the **status to claim from**: `claim_next(status, ids: ["T-n"], ttl_seconds: 1800)`;
- the worktree path, the branch and **`START`** (literal SHA);
- **the hand-off**, exactly: impl → `advance(T-n, to: "<next stage>")`; QA →
  `advance(T-n, to: "<next stage>")`; the last stage → "comment your outcome and
  report; don't advance or complete"; can't finish → "comment, then
  `advance(T-n, to: "<ready status>")`";
- "follow the repo's CLAUDE.md / AGENTS.md; run its checks; commit with its
  conventions";
- "do not push, merge or open a merge request";
- **minimal change**: "change only what this ticket needs. A defect you didn't
  cause: fix it only if trivial (🔧, its own commit, at most 3), otherwise report it
  as a 📋 draft with a plain-language abstract";
- the process rules from `herdr.md`, verbatim;
- impl only: "plan first; after approval build, run the checks, commit, hand off,
  and report the commits and the test counts". Put the build and commit steps in
  the opening brief, or the approved plan ends as uncommitted work.

Withhold your hypotheses about where bugs are. Give a known failure its whole
mechanism, not just its name.

## Waiting

Dispatch, then start `phase-done.sh` (beside this file) as a **background job of
your harness**, never `&`:

```bash
bash <this skill's dir>/phase-done.sh <agent> --worktree <path> --base <START>
```

It wakes you on FINISHED, BLOCKED, IDLE-WITH-SHELL, TIMEOUT (re-arm) or GONE.
The board confirms: read the ticket's status and lease. **Re-arm after every
interaction** with a worker. Don't loop on `wait_for_changes`: each call costs a
turn, and it can't see a plan gate.

**After a restart or compaction**, rebuild state before anything else:
`query_tickets` for the picked ids (`fields: "+lease"`) plus `herdr agent list`.
A ticket whose lease lapsed with no live worker: re-dispatch its stage from the
stage it's in.

## 4. Close-out (run it, don't ask)

Per ticket, after the last stage reports:

1. **Terminal gate**: the worktree is clean, `git log START..HEAD` matches what the
   workers reported, the repo's fast checks pass **when you run them**, and each
   e2e result was on the final tip (or is reported as not run). Review's cap hit
   with 🔴 open is red.
2. **Red**: comment why on the ticket, `advance(T-n, to: "<ready status>")`, stop
   and report.
3. **Green**: `git fetch`, rebase onto the fresh base (conflicts: hand them to a
   worker, never resolve by taking one side wholesale), re-run the fast checks,
   `git push -u origin <branch>`, and open the merge request the repo's way.
4. `complete(T-n)` with **one** outcome comment: branch, merge request, commits,
   checks run with counts, what was not run and why, 🔧 fixed inline, 📋 filed.
5. **Tear down**: exit the workers, close their tabs, remove the worktree. **The
   branch survives.**
6. **Report**: per ticket, the merge request, the counts, what wasn't run, what
   you answered under `fully auto`.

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
- Do a stage's work yourself, or advance a ticket for a worker whose stage isn't
  done.
- Push without fetching and rebasing first.
