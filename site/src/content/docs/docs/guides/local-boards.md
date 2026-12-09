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
