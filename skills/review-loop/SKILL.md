---
name: review-loop
description: Review a ticket's branch until it is clean - each pass runs the review skill in this session, then fix 🔴🟠🟡, verify, commit, repeat while it finds 🔴/🟠 (max 5) - then file pre-existing defects as linked tickets and hand the ticket on. Use for "review T-12", a review stage on the board, or a commander review worker.
---

# Review loop

`review-loop T-12 [BASE]` reviews the work on the current branch for ticket
T-12, fixes what the review finds, and hands the ticket on. Without a ticket id it
runs the same loop with no board steps.

## On the board

- **Started by a commander?** It holds the lease and moves the ticket: skip the
  claim, heartbeat and hand-off steps here. Comment on the ticket yourself as
  below, and report passed or failed with why.
- **Claim first:** `claim(ids: ["T-12"], ttl_seconds: 1800)`. It claims the
  ticket in the status it sits in, the review stage (e.g. `in_review`). If it is
  leased by someone else, stop and say so.
- **Heartbeat** between passes, so it never lapses mid-review.
- **One outcome comment** at the end (below), plus a comment as it happens for
  anything that changes the spec (e.g. a finding you won't fix, and why). Then
  hand off: plain `advance` (the next status in board order), in one `batch`
  with the outcome comment. Claiming never moves the ticket; you move it.
- **Can't finish clean** (cap hit with 🔴 still open, or a contested 🔴):
  `advance(id, to: <the ready status>)`, in one `batch` with the failed outcome
  comment, so it goes back to implementation. Defects in this change are never
  filed as tickets.

## Setup

1. Never on the default branch: if you are, stop and say so.
2. Commit any uncommitted changes as `WIP: pre-review snapshot`.
3. **BASE**: given by the brief or argument. Otherwise the merge-base with the
   default branch. Keep the literal SHA for every pass.
4. If `git diff BASE` is empty, there is nothing to review: say so and stop.

## Each pass (n = 1..5)

1. **Review in this session**: follow the review skill yourself (from the
   cutie MCP server, as this one is), against
   BASE, for pass <n>. This session is fresh against the implementation; keep it
   fresh against your own fixes too:
   - Re-read `git diff BASE` in full each pass and judge the code as it stands,
     not your memory of the last pass.
   - Treat your own fix commits as new code under review, held to the same bar.
   - Don't soften a finding because you introduced the code it's in.
2. **Write the tally** (`🔴 a` `🟠 b` `🟡 c` `🔵 d`) and the findings list before
   fixing anything, so the pass's judgement is fixed before you touch the code.
3. **Exit clean** when a + b + c = 0.
4. **Stall check:** a 🔴/🟠 you already fixed in an earlier pass, reported again for
   the same defect, gets one materially different fix or is marked *contested* for
   the human. If everything left is contested, stop.
5. **Fix** every 🔴, 🟠 and 🟡 with the minimal change, most severe first. Leave 🔵.
   If you disagree with a finding, skip it and record why.
6. **Verify** with the repo's own checks (its CLAUDE.md / AGENTS.md / README). Never commit a red
   pass.
7. **Commit**: `fix(review): pass n — <summary>`, listing each fix as
   `file:line — headline`, plus the repo's commit trailers. Then apply each 🔧 exactly
   as its Fix line says, **each as its own commit**. A 🔧 that grows beyond its line
   is reverted and becomes a 📋.
8. **Another pass only for 🔴/🟠.** If this pass reported a + b = 0, the loop ends
   clean once its 🟡 fixes are committed. A 🟡-only pass doesn't buy another
   review, because the 🟡/🔵 line shifts from one reviewer to the next and a
   fresh pass always finds a few more borderline calls.

Rules: only add commits. Never stash, reset, rebase, amend or push. **If a commit
hook blocks you, stop and report it**; never `--no-verify` or any other bypass.

## After the loop

- **Runtime code changed since implementation's last end-to-end run?** Run the repo's
  e2e / integration lane once more, as the repo defines it. A lane that can't run is
  reported as **not run, with the reason**, never as passing.
- **File the 📋 drafts** (de-duplicated across passes):
  - For each, `query_tickets(text: "<key phrase>")`. If an open ticket covers it,
    comment the new evidence there.
  - File the rest in **one `batch`** of creates. Title = the headline; body opens
    with the abstract, then the details. Each gets `links: [{type: "relates", id: "T-12"}]`
    and the label `found-in:review`. Leave them unassigned.
- **Outcome comment** on T-12, terse, with `outcome: "passed"` (clean), or
  `"failed"` (can't finish clean); `qt comment --outcome`. Post it last:

  ```
  Review: clean after 2 passes (BASE 1a2b3c4).
  | Pass | 🔴 | 🟠 | 🟡 | 🔵 | Commit |
  | 1 | 1 | 2 | 0 | 3 | 9f8e7d6 |
  | 2 | 0 | 0 | 0 | 2 | — |
  Fixed inline: 🔧 5e4d3c2 stale doc line. Filed: T-31, T-32. Contested: none.
  e2e: re-run, 42 passed.
  ```

- Then hand off (see *On the board*; not under a commander) and report the same
  to whoever started you.
