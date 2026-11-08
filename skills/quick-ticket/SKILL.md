---
name: quick-ticket
description: Work from the team's quick-ticket board - pick up, carry out and hand off tickets, and plan work as tickets with dependencies. Use when asked to work on a ticket (T-123), take the next task, file or plan work, or report progress.
---

# Working with quick-ticket

quick-ticket (`qt`) is the team's ticket board, built for agents. Talk to it
through the `quick-ticket` MCP tools, or the `qt` CLI when no MCP server is
configured (`qt --help`).

## Doing a ticket

1. **Claim, don't read-then-claim.** `claim_next` leases the most urgent ready
   ticket and returns its full spec in one call. To take a specific one, pass
   `ids: ["T-12"]`; if it can't be claimed, the response says why. A later
   stage claims from its own queue the same way: `status: "in_review"`.
   **Claiming never moves the ticket.** It stays in its column, and your lease
   is what shows you're working on it.
2. **Keep the lease alive.** Leases expire (default 5 minutes). On long work
   call `heartbeat` before it runs out, or claim with a longer `ttl_seconds`.
3. **Move it yourself when the stage is done, in one call.** Nothing advances
   automatically.
   - `complete` moves the ticket to done.
   - `advance` hands it to the next stage and releases your lease so that
     stage's agent can claim it. With no `to` it goes to the next status in
     board order; name the stage to be explicit, e.g.
     `advance(id, to: "in_review")`. Check the columns with
     `describe_workspace`, since the next status after `todo` may be
     `in_progress`, not review.
   - Both return `unblocked`: tickets that just became claimable. Dependents
     unblock when a ticket reaches done, or earlier at any status the team
     marked `satisfies_deps` (e.g. review, for stacked PRs).
   - Solo or small teams can just `complete`. Teams with review or QA columns
     `advance` through them.
   - If you can't finish, `add_comment` saying where you got to, then
     `release`.

## Planning work

- Put the whole task in the ticket body: goal, spec, and a "Done when" list.
  The body is what the next agent executes.
- Create an epic and its children in one `batch`, wiring `depends_on` with
  `$refs`. Dependencies drive scheduling: a ticket can't be claimed until
  everything it depends on is done, and `get_plan` shows the parallel waves.
- `parent` is decomposition (epic → task); `depends_on` is ordering. Don't use
  one for the other.
- Reuse existing `key:value` labels (`describe_workspace` lists them) rather
  than inventing near-duplicates.

## Keep responses cheap

Reads are terse by default. Ask for more only when needed, e.g.
`fields: "+body"` or `"+comments"`.
