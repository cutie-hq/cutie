---
title: "Sign in with an identity provider"
description: "Browser sign-in through any OpenID Connect provider."
sidebar:
  order: 8
---

Give `qt serve` an OpenID Connect provider and people sign in with it
instead of pasting tokens. Only such a sign-in mints tokens in the web UI
(see [Agent tokens](/docs/guides/web-ui/)); without these settings, tokens come from
`qt admin token add` (or `--insecure-token-minting`).

```sh
export CUTIE_OIDC_CLIENT_SECRET=...          # environment only, never a flag
bin/qt serve --oidc-issuer https://gitlab.example.com --oidc-client-id <application id> --oidc-name GitLab
# or CUTIE_OIDC_ISSUER / CUTIE_OIDC_CLIENT_ID / CUTIE_OIDC_NAME
```

- **The button** reads "Sign in with <oidc-name>". A name the sign-in page
  recognises (case-insensitive: GitLab, Google, Microsoft or Entra ID, Okta,
  Auth0, Keycloak, authentik) gets that provider's branded button, built from
  its official brand assets (`web/src/lib/auth/brands/SOURCES.md`). Any
  other name gets a generic one. This is cosmetic only: any OIDC issuer works.
- **Register qt with the provider** as a confidential OAuth application with
  the scopes `openid`, `email` and `profile`, and the redirect URI
  `https://<qt host>/v1/auth/oidc/callback` (qt builds it from the request's
  `Host` and `X-Forwarded-Proto`, so behind a proxy keep both). On GitLab:
  Admin Area → Applications (instance-wide; tick *Trusted* to skip the
  consent screen) or User Settings → Applications; *Confidential* on. The
  issuer is the provider's base URL with no trailing slash, exactly as its
  `/.well-known/openid-configuration` reports it.
- **Invite people** in Settings → People: an email (as the provider has it,
  verified), the principal they act as, and a scope. Their first sign-in
  links their provider account; later sign-ins match that account even if
  their email changes. Each sign-in also picks up their display name from
  the provider (the `name` claim), shown in the web UI beside their
  principal and returned by `GET /v1/people` and `GET /v1/identities`. Anyone not invited gets a "not invited" page and no
  account. An email can be in one workspace. Removing a person signs them
  out everywhere and revokes every token that acts as them or that they
  minted (see [Members](/docs/guides/web-ui/)).
- **The first admin** is invited on the server, then signs in through the
  provider; no token is ever pasted:

  ```sh
  bin/qt admin invite add acme you@example.com --scope admin   # principal: the email's local part (--principal to pick one)
  bin/qt admin invite ls acme
  bin/qt admin invite rm acme you@example.com                  # signs them out, revokes their tokens
  ```

  `qt admin` writes the server's `system.db` directly, so it works beside a
  running server (in a container: `docker compose run --rm qt admin invite
  add …`, or `kubectl exec … -- qt admin invite add …`). An invitee joins
  the board's members on their first write; `invite rm` takes away their
  sign-in and tokens, and `qt member rm <principal>` (as an admin) then
  ends their membership.
- The provider is contacted on the first sign-in, not at startup, so qt
  starts while it is down. Try it locally with `make run` and the redirect
  URI `http://127.0.0.1:8080/v1/auth/oidc/callback`.

Development, with hot reload against a real server:

```sh
make dev          # qt serve + bin/qtsim (5,000 tickets on projects PLAT and OPS, six paced agents) + Vite on :5180
                  # CUTIE_DEV_SPEED=5 speeds the agents up; data lives in .cutie/dev
cd web && npm run dev:mock   # the UI alone, on an in-browser simulator (no server)
cd web && npm run storybook  # Storybook on :6006: components and every auth-screen state, network mocked (msw); dev-only
```

Behind a reverse proxy, keep the browser's `Host` header (Caddy does by
default; nginx: `proxy_set_header Host $host`) and allow WebSocket upgrades
on `/v1/ws`.
