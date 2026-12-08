---
title: "Quick start"
description: "A working board and a connected agent in about two minutes, with no server and no login."
sidebar:
  order: 2
---

This gets you a board next to a repo, with an agent working from it. It needs
no server and no account.

## 1. Get `qt`

`qt` is one Go binary: the CLI, the server and the admin tool. Packages are
not published yet, so build it from source. You need Go 1.26 or newer and a C
compiler (the SQLite driver uses CGO).

```sh
git clone https://github.com/cutie-hq/cutie.git
cd cutie
make build            # bin/qt
export PATH="$PWD/bin:$PATH"
```

Use `make`, not a bare `go build`: it sets the `sqlite_fts5` build tag that
search needs.

## 2. Make a board in your repo

```sh
cd ~/code/my-project
qt init               # creates .cutie/ next to .git (asks first; --yes to skip)
qt new "Token store"  # T-1
qt new "Session API" -d T-1 # T-2, which waits for T-1
qt ls --ready         # only T-1: T-2 is blocked
```

The board lives in `.cutie/db`, and `.cutie/` is added to your `.gitignore`.
Every worktree of the repo finds the same board. See
[Local boards](/docs/guides/local-boards/) for how that works.

## 3. Work a ticket

```sh
qt claim              # leases the next ready ticket (T-1) and prints it
qt done T-1           # T-1 → done, then "unblocked: T-2"
```

Claiming never moves a ticket: the lease shows it is taken, and you move it on
when the stage is done. `done` prints what it unblocked, so an agent doesn't
have to ask again. [Concepts](/docs/concepts/) explains why.

## 4. Connect your agents

```sh
qt mcp setup          # registers `qt mcp` in Claude Code, OpenCode and Codex
```

Start your agent in the repo and ask it to work from the board, or run the
`/cutie:skill` skill it now has. The same board serves the agent's tools and
its skills over MCP. [Connect your agents](/docs/guides/connect-agents/) has
the details for each client, and [Agent skills](/docs/guides/skills/) covers
what the skills do.

## Next

- Your team needs one shared board: [run a server](/docs/deploy/server/) and
  log in with [`qt auth login`](/docs/guides/cli/).
- Learn the model: [Concepts](/docs/concepts/).
- Every command: the [CLI reference](/docs/reference/cli/).
