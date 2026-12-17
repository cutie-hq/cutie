---
title: "Local boards"
description: "A board next to your repo: no server, no login."
sidebar:
  order: 1
---

```sh
qt init                  # .cutie/ next to the repo's .git (asks first; --yes, --path, --name, --prefix for scripts)
qt new "Token store"     # T-1
qt claim                 # leases the next ready ticket, as $USER (--as / CUTIE_AS for agents)
qt mcp setup             # agents: registers `qt mcp` (MCP over stdio, same board) in Claude Code / OpenCode / Codex
```

`qt init` creates `.cutie/db` with the default statuses and one project (Main,
prefix T), and adds `.cutie/` to the `.gitignore` next to it unless git
already ignores all of its files. Every
`qt` command run anywhere in the repo, or in any of
its linked worktrees, finds the main checkout's `.cutie/db`. Every local file
cutie keeps lives in `.cutie/`.

The first command starts a small daemon (`qt serve --db`) that serves the
board on a Unix socket next to it (`.cutie/db.sock`, mode 0600; its lock is
`.cutie/db.lock`, its log `.cutie/db.log`, and attachment bytes go in
`.cutie/blobs/`). When that socket path is too long for a Unix socket, the
socket goes in `/run/user/<uid>/cutie-<uid>/` (else `~/.cache/cutie-<uid>/`)
instead — chosen without reading the environment, so an agent harness that
starts `qt mcp` with a scrubbed one reaches the same daemon as your shell.
If that path is too long as well (no `/run/user/<uid>` of your own and a long
HOME), `qt` stops with an error naming the path and the fixes.
Every `qt` process and `qt mcp`
session goes through it, so claims stay atomic across processes. It needs no
token: the socket's file mode is the boundary, every caller is an admin, and
`--as` / `CUTIE_AS` (default `$USER`) names who holds a lease or writes a
comment. It exits after 15 idle minutes (`CUTIE_DAEMON_IDLE`) and the next
command starts it again; a `qt` of another version replaces it, so keep one
`qt` on your PATH. It also exits within about 2 s when its board is deleted
or replaced (`rm -rf .cutie`, a new `qt init`), so it never serves a stale
board. A `qt init` that fails removes what it created, so it can be retried.
`qt admin verify` (no workspace) checks the local board.

## See it in the browser

```sh
qt ui                    # serves the web UI on 127.0.0.1, a free port, and opens it
```

`qt ui` serves the [web UI](/docs/guides/web-ui/) for the repo's local board
and opens it in your browser (`--no-open` only prints the link). It runs in
the foreground until Ctrl-C. Board, list, graph, the Agent View and the
ticket panel work as on a server, and changes made with `qt` or by agents
over MCP appear without a reload.

It prints a URL with a key, `http://127.0.0.1:PORT/?key=…`. Opening it
swaps the key for a cookie, and every request after that needs the cookie,
must name the address `qt ui` listens on as its host, and, when it writes,
must come from the page itself. Those checks stop other websites open in
your browser from using the cookie. They don't stop anyone, or any program,
that has the printed URL: its key is all it takes to get in, so treat the
URL like a password. The key lasts until `qt ui` stops; the next `qt ui`
prints a new one. The browser acts as `--as` /
`CUTIE_AS` (default `$USER`), as an admin, like every other `qt` on a local
board. `qt ui` only forwards the API to the daemon: the daemon still listens
on its Unix socket and nowhere else.

There is no sign-in, so the UI leaves out sign-out, agent tokens, people,
sessions, CI jobs and the audit log. Projects, statuses, labels and
[webhooks](/docs/guides/webhooks/) are in Settings as usual. Webhooks are
delivered by the daemon, so they fire only while it is up: it stays up while
a delivery is pending or retrying, and an idle daemon that has exited starts
again with the next `qt` command or page load.

`--addr host:port` picks where it listens (default `127.0.0.1:0`: loopback,
a free port). It never reads `CUTIE_ADDR`, which belongs to `qt serve`.
**Any address that isn't loopback puts the board on the network**, and
`qt ui` prints a large warning before it serves:

- anyone who can reach the address and has the URL's key gets admin on the board;
- the traffic is plain HTTP, so the key and the cookie travel in clear.

On `0.0.0.0` or `[::]` it prints a URL for each of this machine's network
addresses (IPv4 ones, or IPv6 when it has no IPv4), since only you know which
one another machine can reach, and opens the `127.0.0.1` one on this
machine. To share a board with a team, run [a server](/docs/deploy/server/) instead.

## Move to a server

When the team outgrows the local board, move its tickets onto a
[server](/docs/deploy/server/) with their numbers. Log in (`qt auth login`),
then, in the repo:

```sh
qt export --project T -o board.jsonl
qt --global project add T "Main"    # if the server has no project T yet
qt --global import board.jsonl --project T --map-user anna=anna.k
```

`--global` sends both commands to the login's server instead of the local
board. Your local `--as` names aren't members of the server, so map each one
with `--map-user`. Unmapped assignees are reported and left unassigned;
unmapped reporters and comment authors keep their names. See
[Import](/docs/guides/import/) for the mappings, `--dry-run` and resuming.
Once the server has everything, remove `.cutie/` so that `qt` in the repo
uses the server.

## Which board qt uses

First match wins:

1. `--global`: the server login (`qt auth login`), even inside a repo with a `.cutie/db`;
2. `CUTIE_URL`/`CUTIE_TOKEN` (a server) or `CUTIE_DB` (a local board);
3. a `.cutie/db` found from the working directory up to the repo's top, then in the main checkout (a `.cutie/` that holds a board's other files, such as `db.lock` or `blobs/`, but no `db` is an error: run `qt init` or remove it);
4. the login, with the repo's project (`qt config set project`) or the login's default project (a local board ignores both: they are for the login's server);
5. nothing: in a terminal qt offers to create a local board; otherwise it says to run `qt init`.

`qt config show` prints what it resolved and why. A project is never
required: the repo's (or login's) project is the default for `qt new` and
`qt batch` creates, and filters `qt claim`, `qt ls` and `qt watch`; `--project` overrides it and
`--all-projects` widens it. A local board reads nothing from the global
config, so it has no default project; `qt init --prefix CRM` picks its ticket
prefix. On a branch named after a ticket
(`t-65-pinnable-labels`), `qt get`, `claim`, `done`, `advance`, `release`,
`heartbeat` and `comment` take that ticket when no id is given (`qt claim
--next` claims the next one instead).
