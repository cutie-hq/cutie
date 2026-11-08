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
   `ids: ["T-12"]`; if it can't be claimed, the response says why.
2. **Keep the lease alive.** Leases expire (default 5 minutes). On long work
   call `heartbeat` before it runs out, or claim with a longer `ttl_seconds`.
3. **Finish with one call.** `complete` marks it done and lists the tickets it
   unblocked. To hand off to the next stage (e.g. review), use `advance`. If
   you can't finish, `add_comment` saying where you got to, then `release`.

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
