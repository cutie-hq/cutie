---
name: pair
description: Pair with a human on a ticket against the live app - set up the ticket's worktree and a dev stack you own, then change things while they watch and steer, and hand the ticket on with what was decided. Use for "pair T-12", "let me iterate on T-12", trying a finished change hands-on before merge, or working out a UI problem that has no clear solution yet.
---

# Pairing

`pair T-12` is an implement stage the human steers turn by turn. You make the
changes; they look at the running app and decide. Two common entries:

- **After close-out:** the branch is built, reviewed and has a merge request
  (the ticket's `mr` link), and the human wants to adjust it hands-on before
  merge.
- **Before the work starts:** the ticket names a problem (often UI) with no clear
  solution. You prototype options in the live app until the human picks one.

**Started by a commander?** It holds the lease and moves the ticket: don't
claim, heartbeat, advance or release. Skip *Set up* step 2 and the advances in
*Hand on*. Post the outcome comment as below, then send `Pairing done on T-12
(comment N)` to the commander's address from your brief, the way the brief
says (under Herdr, `herdr agent prompt <address> "<message>"` without
`--wait`; under Orca, `orca terminal send --terminal <handle> --text
"<message>" --enter`, the handle looked up from the address). Pairing that nobody started from a commander runs as written.

## Set up

1. **Read the ticket** with its comments (`fields: "+body,+comments"`). Decision
   comments override the body.
2. **Claim it** (not under a commander): `claim(ids: ["T-12"], ttl_seconds: 1800)`, then
   `advance(T-12, to: <the Active column>, hold: true)` (the first active status
   that isn't a review or QA stage), which moves it and keeps your lease. A done
   ticket refuses a claim: reopen it with a plain `advance(T-12, to: <the Active
   column>)` first, then claim it there. Heartbeat as you work; if the lease
   lapsed while the human was away, claim it again.
3. **The worktree:** the ticket's branch is `<id>-<slug>`, the id lowercased
   (`t-12-filter-bar`). If `git worktree list` shows it checked out, work
   there. Otherwise `git fetch origin --prune` and create one: from the
   existing branch, or a new branch from
   `origin/<default branch>`. When `HERDR_ENV` is `1` (Herdr) or
   `ORCA_TERMINAL_HANDLE` is set (Orca), create it the way that
   backend's *workspace* operation does (`backends/herdr.md` or
   `backends/orca.md` in the
   commander skill, which the cutie MCP server serves with this one)
   and use the path it returns, never a guessed one; otherwise use plain
   `git worktree add`. A new worktree gets the commander skill's *Worktree
   setup* rule (or its row in the repo's `CUTIE.local.md` or `CUTIE.md`), run
   before anything else in it; with `none`
   (or no rule), bootstrap it as the repo's instruction file (CLAUDE.md,
   AGENTS.md) or README says.
4. **Record `BASE`**, the literal SHA of the branch's HEAD now. Review of this
   session's work diffs against it: for a finished branch that is just your
   changes, for a new branch it is everything.
5. **Start the dev stack** from that worktree, the way the repo's instruction
   file says, as a background job of your harness, so you can restart it when it
   needs to.
   If its default ports are taken, use its overrides for free ones; put its data
   where it says scratch data goes. Give the human the URL.

   > Start anything long-lived as a background job of your harness. Never `&`,
   > `nohup` or `( ... & )`. Stop what you started through the harness that
   > started it, or by the pid you captured at spawn. Never signal a process by
   > pattern (`pkill -f`, `pgrep -f | xargs kill`): every checkout's dev server
   > has the same command line, so a pattern kill takes them all. Never stop or
   > reuse a server or container you didn't start; if a port you need is taken,
   > report it.
6. Say in two or three lines what the ticket asks for, what's built so far, and
   what you understood they want to look at. Then follow their lead.

## Pairing

- **Small steps they can see.** Make one change, say what to look at and where,
  and wait. Hot reload shows most UI changes; restart the stack when a change
  needs it.
- **Unclear problem:** offer two or three concrete options and build the one they
  pick, or several side by side behind a toggle when comparing them is the point.
  Say what each costs (code, API surface, frame time) as well as how it looks.
- **Commit at each point the human accepts**, with the repo's conventions. Revert
  what they reject instead of leaving it behind.
- **Record decisions as they're made:** a `Decision (<who>, <date>)` comment on
  the ticket when a choice changes the spec. It overrides the body, and every
  later stage builds from it.
- Out-of-scope defects you notice go in a 📋 list for the outcome comment.

## Hand on

When the human says they're done, run the repo's checks (its instruction file),
then post **one outcome comment**, with `outcome: "passed"` (`"failed"` if the
session settled nothing; `qt comment --outcome`), and move the ticket (under a
commander, send it the hand-on message instead of moving it):

- **Built** (the change is meant to ship): the comment names the commits, the
  checks with counts, and `Review BASE: <BASE>`. Then
  `advance(T-12, to: <the first review stage>)`. Review and QA (when the team
  routes it) run as usual, against `BASE`: `commander T-12` picks the ticket
  up there, or `review-loop T-12 <BASE>` by hand. Pushing and the merge
  request come after them, as always.
- **Decided, not built** (a prototype that settled the design): the comment
  links the decision comment and says what happens to the prototype commits:
  - kept as the start of the implementation: name the branch and its tip;
    review then diffs against the default branch, so the prototype is reviewed
    like any other code;
  - or thrown away: reset the branch to `BASE` (or delete it if it was new
    and the human agrees).

  Then `advance(T-12, to: <the ready status>)`, which queues it for
  implementation.

Stop the dev stack and anything else you started, through the harness that
started it. Leave the worktree for the next stage; say its path. Pushing,
merging and opening a merge request are for close-out, not this stage.

```
Paired with alice: the filter bar moved into the page header (decision 214).
Commits: 3c4d5e6, 7a8b9c0. Checks: unit 412/412; e2e 17/17.
Review BASE: 2feb70c. Worktree: <path>/t-12-filter-bar.
📋 The filter menu loses focus after a selection (pre-existing).
```
