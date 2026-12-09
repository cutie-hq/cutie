---
title: "Why cutie exists"
description: "What cutie is, the problem it solves, and the principles every change is tested against."
sidebar:
  order: 1
---

It started from frustration with how slow Jira and GitHub Issues are for teams
of agents, and a goal: an ultra-fast, simple, **hosted** (teams, not
local-only) ticketing service built for agentic systems. Two findings shaped
everything:

1. **Agents are slowed by turns and tokens, not server milliseconds.** An
   agent's time goes to LLM inference, which takes seconds per turn, so 300 ms
   vs 3 ms per call barely registers. What agents do feel is round trips per
   task, payload size (every byte is input tokens), and polling. So we
   optimise in this order: **fewer turns → fewer tokens → lower latency.**
2. **Raw speed is table stakes; agent-native semantics are the
   differentiator.** Linear is already fast for humans, and trackers built
   for people are shaped around people reading boards. cutie is shaped around
   what an agent does: atomic `claim_next` with leases, compare-and-set
   writes, batch transactions with temp ids, watch-with-cursor, and
   token-cheap responses.

## Principles: test every change against these

- **One call per agent intent.** If a common workflow takes several calls
  (find → read → claim → confirm), add or reshape an operation rather than
  documenting the sequence. `complete` returns what it unblocked; CAS failures
  return the current state, so no re-read is needed.
- **Terse by default.** The default ticket read is about 100 bytes, against a
  target of under 300 tokens. New fields go behind `fields=`. Never echo
  request data, and never send nulls or empty values.
- **Dependencies must drive behaviour, not document intent.** Jira, GitHub
  and GitLab can record blocked-by links, but finding the most urgent ticket
  that nothing blocks means fetching tickets and following links over many
  turns, and turns are what we minimise. Here `claim_next` refuses blocked
  work, `ready` is computed, cycles are rejected at write time with the loop
  named, and `get_plan` returns parallel waves.
- **Keep the ticket small.** The fields are title, body, status, assignee,
  priority, labels, parent, depends_on, links and meta. Extensibility comes
  from `key:value` labels and `meta`, never from a custom-field engine.
  Labels carry a value (`area:api`, `kind:bug`) that you can filter on, with
  `area:*` matching any value.
- **Separate concepts stay separate:**
  - `parent` (a tree of decomposition) vs `depends_on` (a DAG of ordering);
  - `assignee` (ownership) vs `lease` (who is working on this stage right
    now, which expires on its own);
  - `links` carry no scheduling meaning.
- **No workflow engine.** There are four fixed categories (todo / active /
  done / cancelled), and all logic keys off the category. Teams name their own
  statuses, and many can share a category. Transitions are open, because
  agents send work backwards. Every status is a claim queue, which is how
  impl → review → QA hand-offs work. "Blocked" is derived, never a status.
- **Coarse permissions.** Workspace-level read/write/admin, evaluated in
  O(1), with no per-ticket ACLs.
- **The data is tiny, so keep it in memory.** One writer per workspace, reads
  from RAM, an event log as the source of truth, group-committed durability.
  No query planner or ORM on the hot path.
- **Measure p99, not averages.** Jira's problem is the 2-second tail.
  Targets: server p99 under 5 ms, same-region round trip p99 under 8 ms,
  1 tool call to pick up and start a ticket.
- **The API is the product.** The web UI is an admin view over the same API
  and stream. It must not grow semantics the API lacks.

Non-goals: custom-field engines, workflow designers, plugin systems,
fine-grained permissions, cross-workspace dependencies, and being a
human-first product.
