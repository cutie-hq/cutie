---
name: qa
description: Adversarial QA of a ticket's change - run the real app, build real state, probe the flows the change touches, fix what it broke, file what was already broken, then hand the ticket on. Use for "QA T-12", a QA stage on the board, or a commander QA worker. Not a code review and not a test run.
---

# Adversarial QA

`qa T-12` probes the change on the current branch for ticket T-12 the way a
user would, and hands the ticket on. **How** to QA lives here; **when** QA runs is
the team's or commander's call.

## On the board

- **Started by a commander?** It holds the lease and moves the ticket: skip the
  claim, heartbeat and hand-off steps here. Comment on the ticket yourself as
  below, and report passed or failed with why.
- **Claim first:** `claim(ids: ["T-12"], ttl_seconds: 1800)`. It claims the
  ticket in the status it sits in, which is the QA stage (on a board without a
  QA status, QA runs in the review status, after review).
  If someone else holds the lease, stop and say so.
- **Heartbeat** while probing; QA runs long.
- **Comment** a breakage the next stage must know about as you find it, and
  **one outcome comment** at the end. Then hand off: plain `advance` (the next
  status in board order), in one `batch` with the outcome comment. QA in the
  review status (no QA status)? Leave the ticket there for whoever opens the
  merge request, and `release` it.
- **Broken and you can't fix it:** a failed outcome comment saying what breaks
  and `advance(id, to: <the ready status>)`, in one `batch`.

## What QA is

- **Adversarial and unaimed.** You get provenance only: the ticket, the branch and
  the BASE commit. Read the ticket for what the change is *for*; nobody tells you
  where the bugs are, and you don't go looking in the diff.
- **Probing, not reading.** Build real state, run the real app or server the way
  the repo's CLAUDE.md / AGENTS.md / README says to run it (dev server, CLI, browser
  automation), and watch what actually happens. Try the flow the ticket describes,
  then its neighbours: empty and huge inputs, repeat actions, reloads and
  reconnects, two clients at once, permissions, errors.
- **Not a code review and not the test suite.** Reading the diff is review's job,
  and unit and e2e tests belong to implementation and review. Tests that mock the
  data layer pass while the first real click fails; that gap is what you're for.

## When you find something

- **The change broke it:** fix it minimally and commit (repo conventions). Add a
  test only if the fix alone doesn't pin the regression. Re-probe the flow.
- **It was already broken:**
  - 🔧 trivial (a few lines, obvious and settled, off the security path): fix it as
    its own commit. At most 3.
  - 📋 everything else: `query_tickets(text: "<key phrase>")` for an open duplicate
    and comment there; file the rest in **one `batch`**, body opening with a
    plain-language abstract, `links: [{type: "relates", id: "T-12"}]`, label
    `found-in:qa`.

Never push, merge or open a merge request. Never `--no-verify` past a hook. Stop
what you started (servers, browsers) through the harness that started it; never
kill a process by pattern.

## Outcome comment

Post it last, with `outcome: "passed"`, or `"failed"` when it's broken and you
can't fix it (`qt comment --outcome`):

```
QA: probed <flows>. Broke: <what> → fixed in 4d5e6f7. Pre-existing: 🔧 1a2b3c4; filed T-40.
Not run: <probe> — <why>.
```

A probe that couldn't run is reported as **not run, with the reason**, never as
passing.
