---
title: "Rate limiting"
description: "cutie has no built-in rate limiting: what to limit at your proxy."
sidebar:
  order: 6
---

cutie has no built-in rate limiting. Tokens and device codes are 256-bit, so
they can't be guessed, and the two sign-in routes that store something for an
unauthenticated caller are capped: at most 100,000 device sign-ins in
progress (past that, `qt auth login` is refused with a 503 until some expire,
within 10 minutes) and 10,000 MCP client registrations not yet approved (past
that, the oldest unapproved ones are dropped). A public deployment should
still rate-limit the public sign-in routes at its reverse proxy, per client
address, by exact path: `/v1/session`, `/v1/auth/device`,
`/v1/auth/device/token`, `/v1/auth/oidc/login`, `/v1/auth/oidc/callback`,
`/v1/auth/ci/token`, `/v1/oauth/register` and `/v1/oauth/token`. Not all of
`/v1/auth/`: a signed-in person approves device sign-ins under
`/v1/auth/device/<code>`. Don't rate-limit the authenticated API by caller:
agents are bursty, legitimate heavy users.
