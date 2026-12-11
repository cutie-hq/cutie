---
title: "Audit log"
description: "Who minted, rotated and revoked tokens, invited and removed people, signed in, and changed CI trust."
sidebar:
  order: 5
---

cutie records who changed a workspace's access. Each control-plane change
appends one row to an audit log: tokens, people, sign-ins, device and app
approvals, and CI trust. The row is written in the same transaction as the
change, so a change can't happen without its row. Admins read it in Settings,
with `qt audit` or over the API.

Ticket changes and workspace settings (statuses, projects, labels, webhooks,
adding someone to the board) aren't in it. Each ticket's history and the change feed
already record them with their actor: `qt history <id>`, `qt watch`,
`GET /v1/changes`.

## What is recorded

| Action | When |
|---|---|
| `workspace.created` | `qt admin workspace add` |
| `token.minted` | A token is made: in Settings, by `qt admin token add`, by a device sign-in (`qt auth login`), for an MCP client, or for a CI job. Details: who it acts as, its scope, name, owner and kind; for a CI job, the policy and the job's `sub` claim. |
| `token.rotated` | A token's secret is replaced. Details: the new token's id. |
| `token.revoked` | A token is revoked, or an MCP client replays a used code, which revokes the token it gave. |
| `member.invited` | Someone is invited to sign in. |
| `identity.linked` | An invited person signs in for the first time. |
| `member.removed` | A member is removed: their invite, sessions, tokens and CI policies go. Details: how many of each. |
| `session.created` | A browser signs in, with a token or through the identity provider. |
| `session.revoked` | An admin ends a browser session. |
| `device.approved` | Someone approves a `qt auth login` in the browser. Details: device, client, IP and scope. |
| `oauth.approved` | Someone approves an MCP client (such as a claude.ai connector). |
| `ci_policy.added`, `ci_policy.removed` | A CI trust policy is added or removed. Details: the issuer, subject, principal and scope, or how many CI tokens the removal revoked. |

Each row has:
- the time;
- the actor: the principal, or none for the server's own `qt admin` and for an
  MCP client replaying a used code;
- the credential they used, by its listed id:
  - `token:<id>` or `session:<id>`, the ids Settings and `qt admin token ls` show;
  - `qt admin`;
  - `ci:<policy>`;
  - `oidc`;
  - `oauth:<client>`;
- the target;
- details.

To find who made a token that did something, look up its id with
`qt audit --action token.minted,token.rotated` and read the actor and
credential. A rotated token's id is the `new` detail of its `token.rotated`
row.

**Never recorded:**
- secrets: no token values, session cookies, sign-in codes or webhook secrets, only ids and names;
- an invitee's email: the invite row names the principal, so a removed person's
  email doesn't stay behind. Names people type (a token's name, a device's label,
  a CI job's `sub`) are recorded as given;
- failed sign-ins, signing out and denied requests.

## How long it is kept

Forever. The log is append-only: the server can't edit or delete rows. Admin
actions are rare, and the biggest source is one row per CI job, about 200 bytes,
so 100,000 jobs is about 20 MB. It lives in the server's `system.db`, so a
backup of the data directory includes it.

## Reading it

Only admins can read it. Read and write tokens get `forbidden`.

- **Settings → Audit log** in the web UI, newest first, with *Load more*.
- **CLI:**

  ```sh
  qt audit --since 24h
  qt audit --action token.minted,token.revoked --actor anna
  qt audit --json
  ```

  More entries print `(more: --cursor N)`; pass that cursor for the next page.
- **API:** `GET /v1/audit?actor=&action=&since=&cursor=&limit=`, where `since`
  is an RFC 3339 time and `next_cursor` pages back. See the
  [API reference](/docs/reference/api/).

It isn't available to agents over MCP.
