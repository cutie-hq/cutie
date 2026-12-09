---
title: "Web UI"
description: "The board, list and graph views, settings and agent tokens."
sidebar:
  order: 7
---

The web UI is an admin view over the same API: a board, list and graph of a
workspace, live over a WebSocket. It is built into `qt serve`, so there is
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
- A local board (`qt init`) is served over a Unix socket for its own agents
  and has no web UI. Run `qt serve` for a board you want to open in a browser.
- A `read` scope gives a view-only board. Changing projects and statuses, and
  deleting tickets or other people's comments (each behind a confirm), needs
  `admin`. A `write` scope can delete its own comments.

## The views

The left rail picks the project in view (or all of them); the graph draws
another project's tickets that one depends on, or that depend on it, as
dashed stub cards. While the search box or a filter is active, a
collapsed lane's rail shows how many of its tickets match (0 included)
instead of the lane total, so a hit hiding in Done is visible; expanded
lanes show "N of M". Epics
(tickets with children) show their progress on the board, and the ticket
panel shows the parent chain and an epic's plan in `get_plan`'s waves. The
graph draws tickets as cards, dependencies as arrows and epics as nested
trays; hover a card to trace what it waits on and what waits on it.

## Tokens, members and settings

Settings → **Agent tokens** is where anyone mints tokens for their agents,
CLIs and scripts: at most their own scope, shown once, and acting as them
(so their agents' work shows up under their name). Each person lists and
revokes their own (revoking a token revokes only that token); admins see
everyone's, revoke any, and can mint a service token that acts as another
principal (`ci-bot`). **Rotate** is how to replace a token, routinely or
after a leak (`POST /v1/tokens/{id}/rotate`, or
`qt admin token rotate <workspace> <id>` on the server). In one step it
issues a new secret for the same principal, owner and scope, shows it once
with a new id, and kills the old one; nothing about the principal changes.
Don't revoke and then re-mint a service principal's token: in between the
principal has no credential, so it leaves the workspace (its open tickets
unassigned). Device sign-in tokens are replaced by `qt auth login`, not
rotated. Admins also get **People** (who may sign in), **Sessions** (end
another browser's session; it is signed out at once), **CI jobs** (which CI
jobs may sign in, and as whom) and **Webhooks** (add, pause and resume,
rotate the signing secret).

**On a phone** (below 768 px wide) the UI switches to a phone layout:
- the board shows one status at a time (swipe between them), and long-press
  or "Move to…" replaces drag;
- a ticket opens as a bottom sheet;
- the graph lists one epic's tickets in waves;
- Settings is a list of sections, each its own screen.

Desktop is unchanged.

**Tokens never create tokens.** Minting and rotating tokens, and approving a
device or MCP sign-in, take a browser signed in through the identity
provider; on the server, `qt admin token add|rotate` always works. A token,
or a browser signed in with one, is refused (`forbidden`), and Agent tokens
says so instead of offering Mint and Rotate. So a leaked token can never
produce another credential. A server without OIDC, where people sign in with
tokens, can accept the risk instead:

```sh
bin/qt serve --insecure-token-minting   # or CUTIE_INSECURE_TOKEN_MINTING=1; logged as INSECURE at startup
```

With it, a token or a token sign-in mints, rotates and approves as an SSO
sign-in would. **What that accepts:** a leaked token can mint tokens that
outlive its own revocation, until its owner's tokens are revoked. A token made
this way is owned by the minting token's owner (its principal when it has
none, as for a `qt admin` token), so after a leak revoke everything that owner
owns, or remove them as a member. A CI job's token never mints. Tokens minted
with a token before this rule keep working after an upgrade but no longer die
with the token that minted them; an admin lists them in Agent tokens → All
(or `qt admin token ls`) and revokes any not wanted.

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
