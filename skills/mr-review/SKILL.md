---
name: mr-review
description: Answer a merge request's review bot (Cubic, CodeRabbit, ...) and its CI after the merge request is open - wait for the bot's review, judge each comment against the code, fix with a minimal commit pushed to the merge request's own branch, answer and resolve every thread, and repeat until the bot is clean on the head and CI is green (max 5 rounds). Use for "answer the review on PR #12", "mr-review T-12", or a commander mr-review worker. Not review-loop, the local review before the merge request exists.
---

# Merge request review

`mr-review T-12 [<merge request URL>]` answers the review bot on ticket T-12's
open merge request until the merge request is ready for a human to merge. It
runs after the merge request opens; review-loop, the local review, runs before.
Without a ticket id it runs the same rounds with no board steps.

## The host specifics: the team rule

This skill works with any code host and any bot. How this repo's bot behaves
comes from the *Merge request review* team rule: the first row of that name in
`CUTIE.local.md`, then `CUTIE.md` (both at the root of your checkout), then the
repo's instruction file (AGENTS.md, CLAUDE.md). It names:

- the bot, and how its review starts (by itself when the merge request opens, or
  on a trigger comment);
- how to wait for it, and what says it has finished with a commit (often a
  check on the commit: a clean pass may post no review at all);
- how to read its findings, reply in a thread and resolve the thread;
- how to read a failed CI job.

No row (or `none`): work these out from the merge request itself (its reviews,
comments and checks, through the host's CLI), and name the commands you used in
your outcome comment, so the team can write the row.

## On the board

- **Started by a commander?** It holds the lease and moves the ticket: don't
  claim, heartbeat, advance, complete or release. Post your outcome comment
  last, then report passed or failed with why.
- **By hand**, you don't move the ticket either: the merge request is already
  its hand-off. Comment on it as below.
- Comment as it happens anything the next reader needs (a finding you decline
  that changes the spec, a blocker); never progress notes.

## Setup

1. **The merge request**: the URL you were given, else the ticket's `mr` link
   (`get_ticket`, `+links`), else the open merge request for the current
   branch. None open: stop and say so.
2. Never on the default branch: if you are, stop and say so.
3. **In step with the remote**: `git fetch`, then compare the branch with its
   remote. Behind: fast-forward. Diverged: stop and report it; never rebase or
   force-push over someone else's commits.
4. If the rule says the bot's review must be requested and it has never
   reviewed this merge request, request it, once.

## Each round (n = 1..5)

1. **Read the merge request first**, then wait for what is still missing: the
   bot finished with the head commit (its check, as the rule says, not reviews
   alone), and CI finished on the head. Wait as the rule says, however your
   harness waits best: a background job is normal (Claude Code refuses a
   foreground sleep). Under a commander that's fine: its watcher counts a
   running shell as busy, so commander wakes on your outcome (Herdr's watcher
   also says `IDLE-WITH-SHELL` after 10 quiet minutes). Wake events often
   carry no details, and miss anything from before you started listening, so
   re-read the merge request after every wake. Your own replies can fire
   review events too. Still waiting on the same head after an hour: stop, not
   ready (say what never finished).
2. **List what needs answering**: the bot's unanswered threads, its result on
   the head, and every failed CI job.
3. **Judge each comment against the code**, not by the bot's confidence or its
   suggested prompt. Each one is either:
   - **fixed**, with the minimal change;
   - **declined** with a reason the code supports (what the bot missed);
   - **answered another way**, such as qualifying the docs instead of building
     what it asked for, when building it would undo a decision on the ticket.
   A comment that needs a product decision, or contradicts the ticket or its
   approved plan, is left open for the human: the merge request is not ready.
4. **CI**: read each failed job the rule's way. For browser tests, read the
   failure's trace, not only the log line, which can point at the wrong step.
   Fix what this change broke. A failure it didn't cause (a flake, a broken
   default branch) is reported, not fixed: the merge request is not ready.
5. **Fix**, most severe first, then run the repo's own checks (its instruction
   file). Never push a red commit. Make one commit for the round,
   `fix(review): <bot> on <merge request ref>: <summary>` in the repo's commit
   conventions and trailers, and push it to the merge request's branch.
6. **Answer every bot thread**, after the push so the commit exists: what
   changed and in which commit, or why nothing did. Then resolve it, unless
   step 3 left it for the human. A thread a person opened is theirs: answer it
   if you can, never resolve it, and report it.
7. **Ready** when the bot has finished with the head, each of its findings is
   fixed or answered (a reasoned decline counts), and CI is green on the head:
   stop. Pushed a fix: the next round waits for the bot on the new head
   (request its review again if the rule says each push needs it). Pushed
   nothing and not ready (left for the human, a CI failure this change didn't
   cause): stop, not ready.

**Stall check**: a finding you already fixed in an earlier round, raised again
for the same defect, gets one materially different fix or a reasoned decline,
never the same fix twice. Still not ready after round 5: stop.

Rules: only add commits. Push only to the merge request's own branch. Never
force-push, rebase, amend, merge, or push to the default branch. A conflict
with the default branch is not yours to rebase away: the merge request is not
ready. **If a commit
or push hook blocks you, stop and report it**; never `--no-verify` or any
other bypass. Merging stays with the human.

## Outcome

With a ticket, post one outcome comment on it, last, after your final push:
`outcome: "passed"` when the merge request is ready, `"failed"` when it isn't,
with why (the cap hit with findings open, a CI failure the change didn't cause,
a conflict with the default branch, a comment that needs a human, a bot or CI
that never finished). `qt comment --outcome`:

```
MR review: ready after 2 rounds (PR #34, head 1a2b3c4).
| Round | Comments | Fixed | Declined | Commit |
| 1 | 7 | 6 | 1 | 9f8e7d6 |
| 2 | 0 | — | — | — |
Declined: the export schema's optional fields (every field is optional, so every line already validates).
CI: green on 1a2b3c4. Open for the human: none. Merging stays with the human.
```

List defects the change didn't cause (a flake, a broken test elsewhere) as 📋
drafts with a plain-language abstract; don't file them. Then report the same
to whoever started you; without a ticket, that report is the outcome.
