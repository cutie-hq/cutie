---
title: "Troubleshooting"
description: "Common errors and what they mean."
sidebar:
  order: 90
---

Errors from the API and MCP look like
`{"error":{"code":"...","message":"...","hint":"..."}}`. The hint says what to
do next.

## Error codes

| Code | Meaning | What to do |
|---|---|---|
| `version_conflict` | The ticket changed since you read it, and your `if_version` was stale. | Use the current state returned in the response and retry. |
| `unauthorized` | No token, a wrong one, or a revoked one. | Check `qt auth status`, or sign in again. |
| `forbidden` | Your token's scope is too low for this, or the action isn't allowed. | Use a token with the needed scope (read, write or admin). |
| `cursor_reset` | A watch cursor no longer matches history (HTTP 410, WebSocket close 4410), for example after a restore. | Reload from a fresh snapshot and watch from there. |
| `invalid` | The request is malformed, a field or query parameter is unknown (cutie rejects both on purpose; the hint lists the known parameters), or a body is too large. | Fix the request. Bodies hold up to 512 KiB, comments up to 64 KiB, and a search up to 64 words and 2 KiB, where punctuation splits words (`claim-next` is two). |
| `too_broad` | A text search matched more than 10,000 tickets. | Add more words, or filter by status or label. |

## Claiming says nothing was leased

`qt claim` with named ids leases all of them or none, and prints why for each
(`blocked by AUTH-1`, already leased, finished, or has open children). It still
exits 0. A ticket with open children is a container and can't be claimed: claim
its children.

## `qt` can't reach a local board

A local board's daemon listens on a Unix socket. If the path would be too long
for a socket, `qt` moves it under `/run/user/<uid>/` and then `~/.cache/`, and
if neither fits it stops and names the path and the fixes. See
[Local boards](/docs/guides/local-boards/).

## An agent started by Codex can't find the board

Codex starts MCP servers with only `HOME`, `PATH` and a few basics, so `CUTIE_*`
variables from your shell don't reach `qt mcp`. Sign in with `qt auth login`,
or set the variables with `-e` in the repo's entry. See
[Connect your agents](/docs/guides/connect-agents/).

## OpenCode loads the tools but not the skills

Release builds of OpenCode load a server's skills only with
`experimental.mcp_skills: true`. A repo-level `qt mcp setup` sets it for you. A
user-level setup never edits your global OpenCode config, so set it yourself.

## Claude Code asks again to use a cutie skill

Claude Code asks before it loads a skill served by an MCP server:

```
Use skill "cutie:skill"?
Skill changed. This skill can direct Claude to run code.
Version sha256:92de3380… · Its provider can change it at any time.
From the MCP server "cutie"
```

An agent nobody is watching, such as a commander worker, waits there until
someone answers.

**Allow this version** saves a rule pinned to that version,
`Skill(cutie:skill@sha256:…)`, one per skill. When the server serves a new
version (after a cutie upgrade or a server update), the rule stops matching and
the prompt comes back with "Skill changed". A rule that names only the skill,
`Skill(cutie:skill)`, doesn't stop it. To trust every version of every cutie
skill, add one rule to `permissions.allow` in `~/.claude/settings.json`:

```json
{ "permissions": { "allow": ["Skill(mcp__cutie__*)"] } }
```

Any version the server serves then loads without asking, so add it only for a
server you trust, such as your own or your team's. It replaces the pinned
rules. It needs Claude Code 2.1.331 or later and a cutie server added at user
or local scope (`qt mcp setup`'s defaults), not in `.mcp.json`. Claude Code
reads it only from your user settings, not from a repo's `.claude/` files. A
prompt already on screen still needs one answer.

Plan mode asks every time, whatever the rules say (`Cannot call cutie:skill
while in plan mode.`). No setting turns that off: only a session started with
`--allow-dangerously-skip-permissions` skips it. Answer **Allow once**, or load
the skill after leaving plan mode.

## The browser board stops updating

The board follows `/v1/ws`. WebSocket handshakes from a browser must pass a
same-origin check, so a reverse proxy has to preserve the `Host` header. See
[Deploy](/docs/deploy/docker/).

## Still stuck

Search the [issues](https://github.com/cutie-hq/cutie/issues), and open one
with the command you ran and what it printed. For a vulnerability, use the
[security policy](https://github.com/cutie-hq/cutie/security/policy) instead.
