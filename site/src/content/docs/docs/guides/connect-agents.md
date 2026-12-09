---
title: "Connect your agents (MCP)"
description: "Register cutie with Claude Code, OpenCode and Codex, or point any MCP client at it."
sidebar:
  order: 3
---

MCP (streamable HTTP) is served at `/mcp` with the same bearer token.
`qt mcp` serves it over stdio instead, with whatever board `qt` resolves in
the agent's working directory (a local board, or the login's server with the
repo's project as the session's default):

```sh
qt mcp setup claude|codex|opencode   # no name: every supported client found on PATH
qt mcp setup --as w1     # in a local-board repo: its own lease identity
qt mcp setup --dry-run   # show the change only
```

`qt mcp setup` registers a `cutie` server running `qt mcp`. Where
it goes depends on where you run it:

- **In a repo with a local board** (`qt init`), it writes that repo's entry,
  with no sign-in, so sessions elsewhere never start a server with no
  board behind it.
- **Anywhere else**, it signs in first (`qt auth login`: it asks for the
  server's URL, then one browser approval) unless there is a working login,
  and writes the user-level entry, which serves every repo. One sign-in
  serves the CLI and MCP.

`--scope local|project|user` picks one instead:

| Client | `local` (local board's default) | `project` (for a team to commit) | `user` (default elsewhere) |
|---|---|---|---|
| Claude Code | `claude mcp add-json --scope local`: private, filed under the main checkout, so the repo's worktrees share it | `--scope project` (`.mcp.json` at the repo's top) | `--scope user` (`~/.claude.json`) |
| OpenCode | `opencode mcp add` (`opencode.json` at the repo's top) | the same | `opencode mcp add --global` (`~/.config/opencode/opencode.json`) |
| Codex | `codex mcp add` with `CODEX_HOME` set to the repo's `.codex` (`.codex/config.toml` at the repo's top) | the same | `codex mcp add` (`$CODEX_HOME/config.toml`, default `~/.codex/config.toml`) |

Claude Code can keep a repo's entry private to you (`--scope local`).
OpenCode and Codex document a user-level config and a shared project file
(`opencode.json`, `.codex/config.toml`) but no private per-repo option that we
could find, so a local board's entry for them goes in that project file. A new
worktree has it once the file is committed, or when you run `qt mcp setup` in
that worktree.

Things to know:

- **An existing `cutie` entry is replaced**, with the change shown and tokens
  masked, so a URL with a pasted token becomes the `qt mcp` entry. Entries with
  other names are never touched. In a repo's entry, `--as` and `-e KEY=VALUE`
  add what that repo needs, and it overrides the user-level `cutie` entry
  with nothing duplicated.
- **Claude Code** asks once to approve a project's `.mcp.json` servers.
- **Codex** reads a repo's `.codex/config.toml` only in a project it trusts,
  and asks the first time you start it there. In our testing it starts MCP
  servers with only `HOME`, `PATH` and a few basics, so `CUTIE_*` variables or
  a non-default `XDG_CONFIG_HOME` in your shell don't reach `qt mcp`. Setup
  says so: sign in with `qt auth login`, or set them with `-e` in a repo's
  entry.
- **OpenCode** loads a server's skills only with `experimental.mcp_skills`
  on. A project-level setup sets it in the repo's `opencode.json`, which you
  commit so clones get it too, and a `false` you set yourself is left alone.
  A user-level setup never edits your global OpenCode config, so until the
  flag is on by default, set `experimental.mcp_skills: true` there yourself to
  load the skills. Without it you still get the board's tools.
- **No board or login:** `qt mcp` exits with one line on stderr saying to run
  `qt auth login` or `qt init`.

Without qt, point a client at `/mcp` directly:

```sh
claude mcp add --transport http cutie http://localhost:8080/mcp \
  --header "Authorization: Bearer $CUTIE_TOKEN"
```

An `X-Cutie-Project: <prefix>` header on every MCP request (`/mcp` is stateless)
makes that project the default for `create_ticket`, `batch` creates, `claim_next`
and `query_tickets` (`project: "*"` means every project); `qt mcp` sends the
repo's project.

### Connect a URL-only client (claude.ai)

Clients that take only a URL, such as claude.ai custom connectors, connect
through the MCP authorization flow, with cutie as the authorization server. Add
`https://cutie.example.com/mcp` as the connector's URL and leave the OAuth client
fields empty, then click Connect. The browser opens cutie's approve page (signed
out, it goes through sign-in first). Approving takes a sign-in through the
identity provider: a server without OIDC offers this flow only with
`--insecure-token-minting` (see [Agent tokens](/docs/guides/agent-tokens/)); otherwise give the client
a token from `qt admin token add`. The page shows the app's name and where
approving sends the access; choose the access (write by default) and Approve.
Nothing is pasted into the client.

The app gets an ordinary token that acts as you, named after it (e.g.
`Claude (claude.ai)`). It appears in Settings → Agent tokens, and stops
working after 90 days unused. Revoking it disconnects the app, which asks to
connect again. There are no refresh tokens. qt must be reachable over https from where the client runs
(Anthropic's servers, for claude.ai). Command-launched clients are simpler
with `qt mcp setup`.
