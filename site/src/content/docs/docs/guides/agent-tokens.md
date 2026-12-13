---
title: "Agent tokens"
description: "How agents, CLIs and scripts authenticate to a cutie server: where tokens come from, scopes, service tokens, rotating and revoking."
sidebar:
  order: 8
---

Everything that talks to a cutie server, whether an agent, the CLI, a
script or CI, sends a bearer token: `Authorization: Bearer cutie_...`. The
same token works for the HTTP API and MCP (`/mcp`). A
[local board](/docs/guides/local-boards/) needs no token at all.

A token has three things:

- **A scope:** `read`, `write` or `admin`, for the whole workspace. There are
  no per-ticket permissions.
- **A principal it acts as:** usually you, so your agents' claims, comments
  and completions show up under your name. An admin can mint a service token
  that acts as another principal, such as `ci-bot`.
- **An owner:** the person who minted it. You list, rotate and revoke the
  tokens you own.

The raw token is shown once, when it is made. The server stores only its
hash, so a lost token can't be recovered: rotate it instead.

## Where tokens come from

Most of the time you never handle one. Signing in makes a token of its own
for the thing that signed in.

| Token | Made by | Lasts | Replaced by |
|---|---|---|---|
| **CLI and `qt mcp`** | `qt auth login`, approved in the browser. Named for the machine (`anna@laptop qt-cli`), write unless you pick otherwise | until 90 days unused | signing in again from the same machine |
| **MCP app** (claude.ai and other URL-only clients) | approving the app's connection in the browser. Named after the app (`Claude (claude.ai)`) | until 90 days unused | connecting again |
| **CI job** | trading the CI provider's job token, with no stored secret ([CI without secrets](/docs/guides/ci-without-secrets/)) | 15 minutes | the next job |
| **Agent token** | Settings → **Agent tokens** → Mint, for agents, scripts and anything else | until revoked | Rotate |
| **Server token** | `qt admin token add` on the server: the first admin, and servers without OIDC | until revoked | `qt admin token rotate` |

Agents launched by Claude Code, OpenCode or Codex use the CLI's login:
`qt mcp setup` registers `qt mcp`, which signs in with it (see
[Connect your agents](/docs/guides/connect-agents/)). Mint an agent token for
anything that can't run `qt`, such as a script, a bot, or an MCP client given a
URL and a header.

## Use a token

```sh
export CUTIE_URL=https://cutie.example.com CUTIE_TOKEN=cutie_...   # override the saved login, for qt and scripts
qt auth login --url https://cutie.example.com --token-stdin < token-file   # or save it as the CLI's login
curl -H "Authorization: Bearer $CUTIE_TOKEN" "$CUTIE_URL/v1/tickets?status=todo"
claude mcp add --transport http cutie "$CUTIE_URL/mcp" --header "Authorization: Bearer $CUTIE_TOKEN"
```

Keep tokens in a secret store or an environment variable, not in a repo.
`qt auth status` shows the login's token masked (`cutie_abcd…wxyz`).

## Mint one

Settings → **Agent tokens** → **Mint**: give it a name (`laptop`,
`triage-bot`) and a scope of at most your own. The token is shown once. It
acts as you and you own it.

**The name is the agent's identity.** Mint one token per agent (`fizz`,
`honey`) and run each agent on its own. A lease it takes records the token's
name as `agent` beside the holder. The web UI shows that name with the holder
under it on the Agent View, and after it on lease bars (`fizz · Anna`), so the
board tells your agents apart; a refused claim reads `leased by anna (fizz)`.
A CLI login's token gives one identity per machine
(`anna@laptop qt-cli`). Rotating keeps the name, and with it the identity. A
token with no name, or the browser itself, leases without an agent label:
the lease shows only the principal it acts as.

Admins can also set **Acts as** to mint a service token for another
principal (`ci-bot`), which the admin owns. That principal becomes a member
of the workspace, so tickets can be assigned to it.

On the server, `qt admin token add <workspace> <principal> --scope <scope>`
always works. It is how the first admin gets in, and how tokens are made on a
server without OIDC. A token made there has no owner, and only admins see it
(Agent tokens → All, or `qt admin token ls`). Add `--name fizz` to name it,
which gives its agent an identity as above.

The API is `POST /v1/tokens` with `{"scope", "name", "principal"}`.

## Tokens never create tokens

Minting and rotating tokens, and approving a CLI or MCP sign-in, take a
browser signed in through the
[identity provider](/docs/guides/oidc/). A token, or a browser signed in with
one, is refused (`forbidden`), and Agent tokens says so instead of offering
Mint and Rotate. So a leaked token can never produce another credential. On
the server, `qt admin token add|rotate` always works.

A server without OIDC, where people sign in with tokens, can accept the risk
instead:

```sh
qt serve --insecure-token-minting   # or CUTIE_INSECURE_TOKEN_MINTING=1; logged as INSECURE at startup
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

## Rotate and revoke

Each person lists and revokes their own tokens in Settings → Agent tokens.
Admins see everyone's (**All**) and can revoke or rotate any.

- **Rotate** replaces a token, routinely or after a leak
  (`POST /v1/tokens/{id}/rotate`, or `qt admin token rotate <workspace> <id>`
  on the server). In one step it issues a new secret for the same principal,
  owner, scope and name, shows it once with a new id, and kills the old one.
  Sign-ins made with the old token end too. Nothing about the principal
  changes. CLI, MCP app and CI tokens don't rotate: signing in again replaces
  them.
- **Revoke** (`DELETE /v1/tokens/{id}`, or `qt admin token rm`) takes effect at
  once and removes only that token. An open WebSocket or `qt watch` (SSE)
  stream gets no further events and closes within about 20 seconds, at its
  next keepalive. Revoking a CLI token signs that machine out; revoking an MCP
  app's token disconnects the app. `qt auth logout` only forgets the login and
  leaves the token working.

Don't revoke and then re-mint a service principal's token: in between the
principal has no credential, so it leaves the workspace and its open tickets
are unassigned. Rotate it instead. Revoking a person's tokens never removes
them from the workspace; removing a member revokes every token acting as them
or owned by them (see [Members](/docs/guides/web-ui/#members-and-settings)).
