# commander: parking and the liaison

Read this at an **escalation**: a gate on *Gates*' "always to the human" list,
caught at intake or with a worker waiting at it. Other gates for the human (the
plan reviews they asked for) wait at the gate, as *Gates* says.

A **parked** ticket (HITL-gated) keeps its worktree, its worker and the
worker's session, if it has them yet; you keep its lease (`watch.sh` renews
it), it carries the `hitl` label, and its slot is free. A **liaison** is a
session where the human
makes the decision, started with your context. It needs two backend operations
beyond SKILL.md's: **open** (an agent in a new place in your own workspace) and
**notify** (tell the human). `backends/<name>.md` has them under *Park and
liaison*.

## Park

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

## Open the liaison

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
> commander. Your only job is this decision: <the question>. Follow
> *Liaison* in the commander skill's `hitl.md`. The commander's address:
> <your address>.

## Liaison

You are the liaison: the human decides with you.

1. Lay out the question: the options, what each means for users, your
   recommendation. Talk it through until the human decides.
2. Read the parked workers' panes and worktrees as you need (a ticket parked
   at intake has neither: read it and the code). You may ask a worker a
   question: a prompt at rest, or at a gate the way its adapter answers a gate
   with changes.
3. Once decided, post `Decision (by <who>): <the decision>` on each ticket,
   **then** relay the decision to each worker in the same way, **then** send
   the commander `Decision posted on T-n (comment N)` at its address (the
   backend's **send**). The comment comes first: it is how the commander tells
   a decision from a question.
4. Exit as your agent adapter says. The commander closes your place.

## On `RESUMED`, or the liaison's message

`WORKER <agent> RESUMED`: a message reached a parked worker.
`Decision posted on T-n (comment N)`: the liaison's message, which can arrive
while `watch.sh` runs; stop that job, act, then re-arm from the same `--since`.
Read the ticket's comments since the park comment. A ticket no longer labelled
`hitl` was already handled.

- **A `Decision (by …)` comment**: the decision is in. Remove the label
  (`update_ticket(T-n, remove_labels: ["hitl"])`) and re-arm with the worker as
  a normal `--worker`; in auto it takes the next free slot. A worker parked at
  its plan gate revises and comes back BLOCKED: step 5 as usual.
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

## Inbox

Every status you give the human, and the exit summary, lists each parked
ticket on its own line: `T-9 · hitl-t9 · <the one-line question>`.

A parked ticket is in flight. With only parked tickets left, keep `watch.sh`
running and wait for the liaisons; the inbox lines say what's waiting on the
human.

**After a restart**, a ticket of yours labelled `hitl` is parked. Read its
comments since the park comment: a `Decision (by …)` there is acted on as in
*On `RESUMED`*; otherwise re-arm its worker as `--parked` (one parked at intake
has none: keep it in `--ids`). The backend's
**list** shows its liaison, if still open.
