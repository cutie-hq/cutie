---
name: skill
description: Work from the team's cutie board - pick up, carry out and hand off tickets, and plan work as tickets with dependencies. Use when asked to work on a ticket (T-123), take the next task, file or plan work, or report progress.
---

# Working with cutie

cutie (`qt`) is the team's ticket board, built for agents. Talk to it
through the `cutie` MCP tools. With no MCP server configured, the `qt` CLI
does the same: each MCP call below has its CLI form beside it in parentheses
(`qt <command> --help` for the rest). It prints terse text; add `--json` for the
server's JSON. It finds the board itself: a local `.cutie/db` in the
repo, else the user's login (`qt config show` says which). On a branch named
after a ticket (`t-12-...`), `qt get`, `qt claim`, `qt done` and `qt comment`
default to that ticket; `qt claim --next` takes the next one. On a local board,
pass `--as <your name>` so your leases and comments are yours.

**Read the board, don't assume it.** Statuses, their order and categories, the
ready status and the labels in use all come from `describe_workspace`
(`qt workspace show`). Never
hard-code a status name another team might not have.

## Doing a ticket

1. **Claim, don't read-then-claim.** `claim_next` (`qt claim --next`) leases
   the most urgent ready ticket and returns its full spec in one call; the ready
   queue is `query_tickets(ready: true)` (`qt ls --ready`). To take specific
   tickets, use `claim(ids: ["T-12"])` (`qt claim T-12`): it leases all of them
   or none, in whatever status they sit, and says why for each one it can't. A
   later stage claims from its own queue the same way:
   `claim_next(status: "in_review")` (`qt claim --status in_review`).
   **Claiming never moves the ticket.** It stays in its column, and your lease
   is what shows you're working on it.
2. **Keep the lease alive.** Leases expire (default 5 minutes). Claim with a
   `ttl_seconds` (`--ttl 10m`) that fits the work, and `heartbeat`
   (`qt heartbeat`) at about half the ttl (each heartbeat renews it by that same
   length). A lease says you are working on it *now*: hold several when you
   really are (tickets done as one change), and `release` (`qt release`) any
   you've stopped touching, because a lease blocks everyone else from claiming
   it.
3. **Read the comments before you start** (`fields: "+comments"`,
   `qt get -f +comments`), and again at natural checkpoints (before you commit,
   before you report): someone may have changed the spec since. A comment headed
   `Plan (approved by …)` is the agreed plan: build from the latest one rather than
   re-planning. Earlier outcome comments say what a previous stage did.
4. **Tell a colleague when your work overlaps theirs.** Once you know what your
   change touches, and it touches shared code (an interface, a schema, a common
   file), look at what else is active: `query_tickets(category: ["active"],
   text: "<the area>")` (`qt ls --category active --query "<the area>"`). If
   another active ticket overlaps (the same files or interfaces, duplicated
   work, or a decision that changes theirs), comment on **that** ticket in one
   call (`qt comment T-12 "<text>"`): your ticket id, what overlaps, and what
   you're doing or need from them. It must make sense without your session. Post
   nothing for incidental contact, and keep working your own ticket.
5. **Move it yourself when the stage is done, in one call.** Nothing advances
   automatically.
   - `complete` (`qt done`) moves the ticket to done.
   - `advance` hands it to the next stage and releases your lease so that
     stage's agent can claim it. With no `to` it goes to the next status in
     board order; name the stage to be explicit, e.g.
     `advance(id, to: "in_review")` (`qt advance --to in_review`), since the
     next status after `todo` may be `in_progress`, not review.
   - Your outcome comment (below) and the move can be one `batch` (`qt batch -f -`):
     `[{"op":"comment","id":"T-12","body":"...","outcome":"passed"},
     {"op":"advance","id":"T-12","to":"in_review"}]`.
   - **Started by a commander?** It holds the lease and moves the ticket: don't
     claim, heartbeat, advance or release. Do your stage, post your outcome
     comment (below) last, after your final commit, and report. That comment
     is what tells the commander your stage is done. It may relay other
     people's comments mid-stage: they take precedence over the body where
     they conflict. One that contradicts work
     you've already done: stop and report the conflict, don't silently rework.
   - Both return `unblocked`: tickets that just became claimable. Dependents
     unblock when a ticket reaches done, or earlier at any status the team
     marked `satisfies_deps` (e.g. review, for stacked PRs).
   - Solo or small teams can just `complete`. Teams with review or QA columns
     `advance` through them.
6. **Can't finish?** `add_comment` (`qt comment`) saying where you got to and
   what's left, then `release`. Work that needs to go back a stage: comment
   why, then `advance(id, to: "<that status>")`; transitions are open.

## Writing tickets

- **Look for it first.** Before filing, search two or three phrasings of the
  idea: the words you'd use, and how a user would describe the behaviour ("who
  is working on what", not just "lease visibility"). Search every status
  (`category: ["todo", "active", "done", "cancelled"]`, so backlog and closed
  tickets count; `qt ls --category todo,active,done,cancelled --query "<words>"`)
  and keep the default relevance order. A match that is done,
  cancelled or in backlog still decides whether you file, link (`relates`) or
  comment on the existing ticket instead.
- **The body is what the next agent executes**, so it must work without
  questions. File it with `create_ticket` (`qt new "<title>" --project <PREFIX>
  --label kind:bug --link relates=T-12 --body-file <file>`, `-` for stdin).
  Open the body with one or two plain sentences: what is wrong or wanted, and
  why it matters. Then the spec, then a **Done when** list that someone else could
  check.
- **Comment what the next reader needs, as you learn it.** Whoever works the
  ticket comments directly: one outcome comment when the stage ends, marked
  with `outcome: "passed"` or `"failed"` (`qt comment --outcome passed "..."`,
  or `qt comment --outcome passed --body-file <file>` for long Markdown, `-`
  for stdin):
  your stage's result, a report to whoever drives the ticket (never set it on
  any other comment). Plus, as they happen, any decision that narrows or
  changes the spec, a blocker you found, or why something can't be done as
  written. Never progress logs ("starting
  tests now"): every comment is input for every agent that reads the ticket
  later.
- **Comment, don't rewrite.** Edit the body (`qt edit T-12 --body-file <file>`)
  only when the spec itself changes, and say so in a comment.
- **Not doing it:** move it to the team's cancelled status
  (`qt advance --to <that status>`) with a comment saying why. Tickets are never deleted; the history stays.
- **Edits race.** Pass `if_version` (`--if-version`) when you change something
  another agent may be editing. A `version_conflict` returns the current
  ticket: re-apply your change to that, don't re-read.

## Planning work

- Create an epic and its children in one `batch` (`qt batch -f <file>`;
  atomic: all or nothing), wiring `depends_on` with `$refs`. Dependencies
  drive scheduling: a ticket can't be claimed until everything it depends on is
  done, and `get_plan` (`qt plan <id>`) shows the parallel waves. "Blocked" is
  derived from that, never a status. A `$ref` stands for the new ticket only in
  a later op's `id`, `parent`, `depends_on` or link `id`; in text (titles,
  bodies, comments) it stays a literal `$ref`. To name a new ticket in text,
  write that text after the batch, from the `refs` map it returns, or create
  the ticket first.
- Prefer several small claimable tickets to one big one: they parallelise, and a
  ticket with open children is a container that can't be claimed itself.
- `parent` is decomposition (epic → task); `depends_on` is ordering. Don't use
  one for the other. `links` (e.g. `relates`) carry no scheduling meaning.
  A link can point at a URL instead of a ticket: `{type: "mr", url}` is a
  ticket's merge request. `add_links`
  (`qt edit T-12 --add-link mr=<url>`) adds one without rewriting the list.

## Labels

Read the team's projects and label conventions first: they add to these and
win where they differ. They come from the *Labels* section of `CUTIE.md` at the
root of your checkout (the setup skill drafts it), then of `CUTIE.local.md`
beside it (personal, gitignored), which wins over `CUTIE.md`. Label conventions
in the repo's instruction file (AGENTS.md, CLAUDE.md) count too, below both
files.

Reuse the labels `describe_workspace` lists rather than inventing
near-duplicates. They are `key:value`:

- `kind:` what it is (`kind:feature`, `kind:bug`, `kind:epic`).
- `area:` the part of the system (`area:api`, `area:web`).
- `found-in:review` / `found-in:qa`: filed by a review or QA pass about a defect
  the change didn't cause. Such tickets link `relates` to the ticket being worked.
- `qa:required`: this ticket must go through QA (after review) before it closes.

## Keep responses cheap

Reads are terse by default: absent fields are empty or false, not missing.
Ask for more only when needed, e.g. `fields: "+body"` or `"+comments"`, or
`"all"` for everything, comments included (`-f`/`--fields`). A list
(`query_tickets`) never returns comments. To wait for something on the board,
use `wait_for_changes` (`qt watch`) with a cursor rather than re-querying in a
loop.
