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
qt mcp setup claude      # or opencode, codex; no name: every supported client on PATH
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

OpenCode and Codex have no private per-repo config, so their repo entry is
a file that a new worktree only gets once it's committed (or run `qt mcp
setup` in each worktree). Codex reads a repo's `.codex/config.toml` only in
a project it trusts, and starts MCP servers with only `HOME`, `PATH` and a
few basics: `CUTIE_*` variables or a non-default `XDG_CONFIG_HOME` in your
shell don't reach `qt mcp` (setup says so; sign in with `qt auth login`, or
set them with `-e` in a repo's entry). A repo's entry has the same name as the user one, so it
overrides it with nothing duplicated (`--as`, `-e KEY=VALUE` add what that
repo needs). For OpenCode, setup also sets `experimental.mcp_skills:
true` in the repo's `opencode.json` (committed, so clones get it too):
release builds load a server's skills only with that experiment on. One
set to `false` yourself is left alone, with a line saying the skills stay
off. A user-level setup never edits your global opencode config: until
the flag goes GA (default on in releases — it merged 2026-11-25 and
releases are about weekly, so the window is likely brief), a user-scope
setup loads the board's tools but not its skills; set
`experimental.mcp_skills: true` yourself in your own opencode.json to
turn them on. Claude Code asks once to approve
a project's `.mcp.json`
servers. An existing
`cutie` entry, such as a URL with a pasted token, is replaced, with
the change shown and tokens masked. Entries with other names are never
touched. If `qt mcp` starts without a board or login it exits with one line
on stderr saying to run `qt auth login` (or `qt init`).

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
`--insecure-token-minting` (see [Agent tokens](/docs/guides/web-ui/)); otherwise give the client
a token from `qt admin token add`. The page shows the app's name and where
approving sends the access; choose the access (write by default) and Approve.
Nothing is pasted into the client.

The app gets an ordinary token that acts as you, named after it (e.g.
`Claude (claude.ai)`). It appears in Settings → Agent tokens, and stops
working after 90 days unused. Revoking it disconnects the app, which asks to
connect again. There are no refresh tokens. qt must be reachable over https from where the client runs
(Anthropic's servers, for claude.ai). Command-launched clients are simpler
with `qt mcp setup`.
