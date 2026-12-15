---
title: "Web UI"
description: "The board, list, graph and agent views, members and settings."
sidebar:
  order: 7
---

The web UI is an admin view over the same API: a board, list, graph and
agent view of a workspace, live over a WebSocket. It is built into `qt serve`, so there is
nothing else to run.

## Open it

Start a server and open it in a browser:

```sh
qt admin workspace add acme                      # first time only
qt admin token add acme you --scope admin        # prints a token once; keep it
qt serve                                         # then open http://localhost:8080
```

The sign-in page asks for an **API token**: paste the one you just made. If the
server has an [identity provider](/docs/guides/oidc/), it offers a "Sign in
with ..." button instead, and "Use an API token instead" is still there. The
server starts a session either way, and the browser holds only its id, in an
HttpOnly cookie.

- `qt serve` listens on `:8080` by default. Use `--addr` to change it, and put
  a TLS proxy in front for anything beyond your own machine.
- The Docker image, the Homebrew formula and the packages include the UI. So
  does `make release`. A `go install` build or `make build` has none, and the
  UI is then not served at `/` (`--no-ui` also turns it off).
- A local board (`qt init`) has no web UI by default: `qt ui` serves one on
  `127.0.0.1` for as long as it runs, with no sign-in
  ([Local boards](/docs/guides/local-boards/#see-it-in-the-browser)).
- A `read` scope gives a view-only board. Changing projects and statuses, and
  deleting tickets or other people's comments (each behind a confirm), needs
  `admin`. A `write` scope can delete its own comments.

## The views

The left rail picks the project in view (or all of them); the graph draws
another project's tickets that one depends on, or that depend on it, as
dashed stub cards. While the search box or a filter is active, a
collapsed lane's rail shows how many of its tickets match (0 included)
instead of the lane total, so a hit hiding in Done is visible; expanded
lanes show "N of M". A leased card shows the holder's avatar, if it has
one, then the agent's name and, when the agent runs on someone's token, the
account it works for (`fizz · Anna Kowalski`); with no agent, the holder's
name alone. Then the time left on the lease.
Claiming doesn't move a ticket, so the ready lane's header counts its leased
tickets too, as the active lanes' do. Epics
(tickets with children) show their progress on the board, and the ticket
panel shows the parent chain and an epic's plan in `get_plan`'s waves. The
graph draws tickets as cards, dependencies as arrows and epics as nested
trays; hover a card to trace what it waits on and what waits on it.

An open ticket, in the side panel or expanded (`f`), has its own address,
`/tickets/T-12`, so you can copy a link to it from the address bar. Back
closes it: moving from ticket to ticket in the panel adds no Back steps.
A link opened fresh shows the ticket expanded, over the view you used last.

### Share a view

Your filters (the project, labels, people, priority, epic, "hide epics",
and the list's sort) are kept in your browser. **Copy link** in the filter
bar (on a phone, in the Filters sheet) copies the view's address with those
filters and the search text in it, e.g.
`/board?project=T&labels=area:api,kind:bug&priority=1`. "Reported by me"
becomes your name, since "me" would mean whoever opens it. A ticket link
copied from the address bar carries them too.

Opening such a link shows its filters under a banner, *Shared filters, not
saved to your board*. Your own saved filters are left alone: switching
between Board, List, Graph and Agents keeps the shared ones, and changing
them updates the address, not your saved filters. **Keep these** makes them
your own; **✕** closes the shared view and brings your own filters back.
Anything the link names that this workspace doesn't have (a label, person
or epic) is left out, and a message says so.

**Agents** (`a`) shows what each agent is holding right now, and at which
stage: a desk per agent that has ever claimed work, A to Z. Desks keep
their place: one with nothing to do greys out where it is. Each desk has the
same wells, one for the ready status and one for each active status, and
the tickets it holds a lease on stack up from the bottom as small blocks.
The colour is the ticket's `area:` label and the pattern its `kind:`.
Workspace members who have never claimed anything are listed under the floor.
- A desk's big number is its **score**: the stages that agent reported
  passed on the tickets in view, one per outcome comment marked `passed`
  (failed ones don't count). It never resets. With no filter it is the
  agent's all-time total. The project and the filter bar narrow it like
  they narrow the tickets: filter by a sprint label such as `sprint:12` to
  see each agent's score for that sprint. It counts stages, not tickets. An
  agent that takes a ticket end to end as one stage scores 1 for it (each
  further stage it reports passed adds 1), while a pipeline scores once per
  stage (implement, review, QA, ...), spread across the agents that did each. So a team that splits its agents by stage sees
  different numbers from one whose agents work every stage. Deleting an
  outcome comment takes its point away. An idle desk keeps its score. The
  scores load when you first open the view, so the other views don't pay
  for them; until then a desk shows no number. Under the
  name, the small line says how many leases the desk holds in view, and how
  many are expiring or out of view.
- An orange outline blinks on a lease about to run out.
- The belt across the top is the ready queue, in the order agents claim it.
- Hover a block for its id and title; click it to open the ticket.
- Claims, moves, completions and lapsed leases animate in 8-bit steps, and
  a desk whose score rises pops a "+1" (a "+2" or more when several
  outcomes land at once).
  They snap into place instead when your system asks for reduced motion,
  or when too many happen at once.
- In the Classic theme the view drops the 8-bit look: desks are cards,
  avatars and blocks are drawn smooth and rounded, and moves glide instead
  of stepping.

The view follows the project and the filters like the others.

## Theme

The board wears cutie's own look by default: black on white with a lime
accent, heavy edges and square corners, in light and dark. **Classic**, the
original softer steel-and-blue board, is one click away. The moon button at
the foot of the rail opens the theme menu:
- Theme: cutie or Classic;
- Mode: Light, Dark or System.

On a phone, both are rows in Settings → Account. The command palette can
switch them too. The choice is kept in this browser only.

## Members and settings

Settings → **Agent tokens** is where people mint, rotate and revoke tokens
for their agents, CLIs and scripts: see [Agent tokens](/docs/guides/agent-tokens/).
Admins also get **People** (who may sign in), **Sessions** (end
another browser's session; it is signed out at once), **CI jobs** (which CI
jobs may sign in, and as whom), **Webhooks** (add, pause and resume,
rotate the signing secret) and **Audit log** (who changed tokens, people,
sign-ins and CI trust: see [Audit log](/docs/operations/audit-log/)).

**On a phone** (below 768 px wide) the UI switches to a phone layout:
- the board shows one status at a time (swipe between them), and long-press
  or "Move to…" replaces drag;
- a ticket opens as a bottom sheet;
- the graph lists one epic's tickets in waves;
- Settings is a list of sections, each its own screen.

Desktop is unchanged.

**Members.** A workspace's members are the principals that can be
assigned: everyone invited, every service principal an admin mints a token
for, and anyone whose token writes. Membership lives in the workspace's
event log (`member.added` / `member.removed`). A person stays a member
until removed: revoking their tokens removes nobody. A service principal
(no invite) leaves when a revoke takes its last credential: its last token
or its last CI trust policy. It is removed as `qt member rm` would remove it, open tickets
unassigned. Revoking your own token never removes you. To hand a service
principal's open tickets to someone, remove it with `--to`. To replace a
credential, rotate it.

```sh
qt member ls [--all]       # GET /v1/people: members (--all: former ones too)
qt member add ci-bot       # admin, POST /v1/members: a member with no credentials (or re-add a former one)
qt member rm ci-bot        # admin, DELETE /v1/members/ci-bot
qt member rm ci-bot --to maya  # same, but maya takes over its open tickets ({"transfer_to": "maya"})
```

Removing a member revokes their invite, sessions and every token acting as
them or owned by them, then unassigns their open tickets (or, with
`--to`, reassigns them) and releases their leases. You can't remove yourself or the last admin. A removed
principal's name isn't reused by a new invite; `qt member add` brings the
same person back first. On a local board, whoever writes first joins, and
`qt member add` names a teammate who hasn't acted yet.

**Assigning.** An assignee must be a current member; anyone else is
refused with `unknown_assignee` and a "did you mean" hint. `me` means you
wherever a person is named, and `-` (or an empty value) unassigns. Each
ticket also records its **reporter**, whoever created it (ask for it with
`fields=+reporter`).

```sh
qt new "Fix login" --assignee me
qt ls --assignee me
qt ls --assignee me,-      # mine or unassigned (any of a comma list)
qt ls --reporter me        # what you filed
```
