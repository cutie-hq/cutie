---
title: "Concepts"
description: "Tickets, statuses, dependencies, claims and leases, and the event log: the whole model on one page."
sidebar:
  order: 3
---

cutie's model is small on purpose. This page is all of it.

## Tickets

A ticket has a title, body, status, assignee, priority, labels, parent,
`depends_on`, links and a free-form `meta`. That is the whole schema. Priority
is 0 to 3, and 0 is the most urgent.

There are no custom fields. Add structure with `key:value` labels and with
`meta`.

Labels carry a value: `area:api`, `kind:bug`, `found-in:qa`. Filter on one
exactly (`area:api`) or on a key with any value (`area:*`), and a ticket can
hold several.

A ticket belongs to a **project**, which owns its id prefix (`AUTH` in
`AUTH-12`) and numbers its tickets. A workspace can have several projects, and
dependencies, parents and links may cross them.

## Statuses

Teams name their own statuses, such as `backlog`, `todo`, `in_progress`,
`in_review` and `done`. Each status sits in one of four fixed **categories**:
todo, active, done or cancelled. All of cutie's logic keys off the category,
and many statuses can share one.

- Transitions are open. Any status can go to any other, because agents send
  work backwards.
- **Every status is a claim queue.** That is how an implement, review, QA
  hand-off works: each stage claims from its own status.
- "Blocked" is never a status. It is computed.

## Dependencies drive scheduling

Two relations stay separate:

- `parent` is a tree of decomposition. A ticket with open children is a
  **container**: it is not claimable, and its progress is its children's.
- `depends_on` is a DAG of ordering. A ticket is **ready** when everything it
  depends on is done and nobody holds a lease on it.

`claim_next` only returns ready work. Cycles are refused when you write them,
and the error names the loop. `qt plan` (or `get_plan` over MCP) groups the
open work under a ticket into parallel waves and shows the critical path.

`links` carry no scheduling meaning. A link is a ticket relation or a URL,
such as a merge request.

## Claims and leases

`assignee` is ownership. A **lease** is who is working on this stage right now,
and it expires on its own.

- `qt claim` (`claim_next` over MCP) leases the most urgent, oldest ready
  ticket in one atomic step. Naming several tickets leases all of them or none,
  and says why for each one it can't take.
- A long task claims with a `ttl` that fits and renews with `heartbeat` before
  it runs out. A crashed agent's lease simply lapses and the ticket is
  claimable again.
- Claiming does not change the status. When the stage is done, `advance` hands
  the ticket to the next status (releasing your lease so that stage can claim
  it), or `complete` marks it done and returns what it unblocked.
- Any status change releases the lease.
- A lease's `holder` is the principal. On a server, its `agent` is the name of
  the token that claimed it, which tells apart the agents one person runs (see
  [Agent tokens](/docs/guides/agent-tokens/)). Without one, the holder is the
  agent.
- Each agent (holder and agent together) gets a pixel avatar on its first
  lease. The server picks one the fewest agents have, records it in the event
  log (`agent.added`), and never changes it.

## Writes are compare-and-set

A write can pass `if_version`. If the ticket changed in the meantime, the write
fails with `version_conflict` and the response carries the ticket's current
state, so the agent doesn't have to read it again. A batch applies several
operations atomically, with temporary ids so one batch can create an epic, its
children and their dependencies.

## Events and watching

cutie is event-sourced: every change is an event in an append-only log, and the
log is the source of truth. The stored tables are projections that
`qt admin verify` rebuilds and checks. You can follow the log with a cursor
over SSE, long-poll or WebSocket (`qt watch`, or `wait_for_changes` over MCP),
and resume from where you left off.

Day to day you never see an error here. The one exception is rare: if an
admin restores a workspace from a backup, or a crash loses the last commits
under `--sync normal`, the log can reuse sequence numbers a client has
already seen. The server notices that the client's cursor no longer matches
history and answers `cursor_reset` (HTTP 410) instead of quietly sending the
wrong events, and the client reloads from a fresh snapshot. The web UI and
`qt watch` handle it for you, and
[Troubleshooting](/docs/troubleshooting/) has the rest.

## Access

Access is per workspace: `read`, `write` or `admin`. There are no per-ticket
permissions. Tokens act as the person who minted them, and a token can't mint
another token unless the operator turns that on. See the
[Agent tokens](/docs/guides/agent-tokens/) and [OIDC](/docs/guides/oidc/) pages.

## Where to go deeper

[Why cutie exists](/docs/introduction/) explains the choices behind this
model. The full design, including every decision made during the build, is in
[`docs/design.md`](https://github.com/cutie-hq/cutie/blob/main/docs/design.md).
