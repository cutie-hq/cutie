---
title: "Sign in with an identity provider"
description: "Let people sign in to cutie with Google, GitLab, Okta, Auth0, Keycloak, authentik or any OpenID Connect provider."
sidebar:
  order: 9
---

With an OpenID Connect (OIDC) provider configured, people sign in to the web UI
with the account they already have, and `qt auth login` and MCP clients approve
through that same sign-in. It is also what lets people mint tokens for their
agents in the web UI (see [Agent tokens](/docs/guides/agent-tokens/)). Without it,
tokens come from `qt admin token add`, or from `--insecure-token-minting`.

## Set it up

1. **Register cutie with your provider** as a confidential web application:
   - redirect URI: `https://<your cutie host>/v1/auth/oidc/callback`
     (cutie builds it from the request's `Host` and `X-Forwarded-Proto`, so
     behind a proxy keep both);
   - scopes: `openid`, `email` and `profile`;
   - note the client ID and the client secret.

   The page for your provider has the clicks: [Google](/docs/guides/oidc/google/),
   [GitLab](/docs/guides/oidc/gitlab/), [Okta](/docs/guides/oidc/okta/),
   [Auth0](/docs/guides/oidc/auth0/), [Keycloak](/docs/guides/oidc/keycloak/),
   [authentik](/docs/guides/oidc/authentik/) and
   [Microsoft Entra ID](/docs/guides/oidc/microsoft-entra-id/).
2. **Get the issuer exactly as the provider reports it.** It must match
   character for character, and a trailing slash counts:

   ```sh
   curl -s https://<provider host>/.well-known/openid-configuration | jq -r .issuer
   ```
3. **Start the server with it.** The secret goes in the environment only,
   never a flag:

   ```sh
   export CUTIE_OIDC_CLIENT_SECRET=...
   qt serve --oidc-issuer <issuer> --oidc-client-id <client id> --oidc-name <provider>
   ```

   Every setting has an environment form for Docker and Kubernetes:
   `CUTIE_OIDC_ISSUER`, `CUTIE_OIDC_CLIENT_ID`, `CUTIE_OIDC_NAME` and
   `CUTIE_OIDC_CLIENT_SECRET`.
4. **Invite the first admin** on the server, then sign in with that account in
   the browser. No token is ever pasted:

   ```sh
   qt admin invite add acme you@example.com --scope admin
   ```

   The principal is the email's local part (`--principal` picks another).
   `qt admin` writes the server's `system.db` directly, so it works beside a
   running server. In a container run `docker compose run --rm qt admin invite
   add ...`, or `kubectl exec ... -- qt admin invite add ...`.

## Providers

| Provider | `--oidc-name` | Issuer looks like | Checked with cutie |
|---|---|---|---|
| [Google](/docs/guides/oidc/google/) | `Google` | `https://accounts.google.com` | not yet |
| [GitLab](/docs/guides/oidc/gitlab/) | `GitLab` | `https://gitlab.com` or your instance's URL | yes |
| [Okta](/docs/guides/oidc/okta/) | `Okta` | `https://<org>.okta.com` or `.../oauth2/default` | not yet |
| [Auth0](/docs/guides/oidc/auth0/) | `Auth0` | `https://<tenant>.<region>.auth0.com/` | not yet |
| [Keycloak](/docs/guides/oidc/keycloak/) | `Keycloak` | `https://<host>/realms/<realm>` | not yet |
| [authentik](/docs/guides/oidc/authentik/) | `authentik` | `https://<host>/application/o/<slug>/` | not yet |
| [Microsoft Entra ID](/docs/guides/oidc/microsoft-entra-id/) | `Microsoft` | `https://login.microsoftonline.com/<tenant>/v2.0` | not yet |

Any other OIDC provider works the same way, with a generic button. The name
only picks the button: a name the sign-in page recognises (case-insensitive:
GitLab, Google, Microsoft or Entra ID, Okta, Auth0, Keycloak, authentik) gets
that provider's branded button, built from its official brand assets
(`web/src/lib/auth/brands/SOURCES.md`). It changes nothing else.

"Checked with cutie" means we have run the sign-in end to end against a real
instance of that provider. The other pages follow each provider's own
documentation and the OIDC standard, and say what to check.

## What the provider has to send

The ID token needs an `email` claim with `email_verified` set to true, or, from
Microsoft Entra ID (which never sends `email_verified`), `xms_edov` set to true.
Without a verified email, a person's first sign-in is refused, so nobody can
take an invite by presenting someone else's address. The `name` claim is
optional: it is shown in the web UI beside the person's principal. The
provider is contacted on the first sign-in, not at startup, so `qt serve`
starts while the provider is down.

## Invite people

Invite people in Settings → People: an email (as the provider has it,
verified), the principal they act as, and a scope.

- Their first sign-in links their provider account, and later sign-ins match
  that account even if their email changes.
- Each sign-in picks up their display name from the provider (the `name`
  claim), shown in the web UI and returned by `GET /v1/people` and
  `GET /v1/identities`.
- Anyone not invited gets a "not invited" page and no account. An email can be
  in one workspace.
- Removing a person signs them out everywhere and revokes every token that acts
  as them or that they minted (see [Members](/docs/guides/web-ui/)).

On the server:

```sh
qt admin invite ls acme
qt admin invite rm acme you@example.com                  # signs them out, revokes their tokens
```

An invitee joins the board's members on their first write. `invite rm` takes
away their sign-in and tokens, and `qt member rm <principal>` (as an admin)
then ends their membership.

## Behind a reverse proxy

Terminate TLS at the proxy, and have it:

- **Redirect `http` to `https`.** cutie serves whatever reaches it and never
  redirects, since it can't tell a deliberate plain-HTTP setup (a LAN-only
  install, local development) from a mistake. Over plain HTTP, the sign-in
  and session cookies travel in cleartext.
- **Set `X-Forwarded-Proto: https`.** It is how cutie knows the browser used
  HTTPS: it marks cookies `Secure`, builds the sign-in redirect URI with
  `https`, and sends HSTS (below). Caddy, Traefik and ingress-nginx set it;
  nginx needs `proxy_set_header X-Forwarded-Proto $scheme`.
- **Keep the browser's `Host` header** (Caddy does by default; nginx:
  `proxy_set_header Host $host`) and allow WebSocket upgrades on `/v1/ws`.
- **Pass cutie's security headers through:** don't strip
  `Content-Security-Policy` or `Strict-Transport-Security`.

On HTTPS requests cutie sends `Strict-Transport-Security: max-age=31536000`,
except to `localhost` or an IP address. It has no `includeSubDomains` and no
`preload`, because cutie can't know what else lives under your domain. HSTS
is sticky: for a year after a visit, the browser uses only HTTPS for that
host, and won't let anyone click through a certificate error there. To set
it at the proxy instead, with your own values, have the proxy replace the
header.

Set `CUTIE_TRUSTED_PROXY=1` (`qt serve --trusted-proxy`) when the proxy sets
`X-Forwarded-For` (Caddy, nginx with `$proxy_add_x_forwarded_for`, Traefik and
most ingresses do). Then the page that approves a `qt auth login` shows the
address the sign-in came from. Leave it off when clients reach `qt serve`
directly. Otherwise anyone starting a sign-in could write the address that
page shows. Without it, behind a proxy, the page shows the proxy's address.
cutie reads only the last hop, the address the nearest proxy saw. Behind a
chain of proxies (a CDN in front of an ingress) that is the next proxy out,
not the client, unless the nearest proxy puts the client's address last.

Anyone signed in can deny a pending sign-in, but only with its code.
`qt auth login` gives the code to the requester alone, in their terminal and
in the link it opens. Whoever obtains the code can deny the sign-in or
approve it, and approving is the greater power. That approval makes a token
for the approver, not the requester.

## Troubleshooting

| You see | Usually |
|---|---|
| A "not invited" page | The email isn't invited, or the ID token has no `email_verified: true` (on Entra, no `xms_edov: true`). Check the provider's page here. |
| Sign-in fails and the server log says the issuer did not match | The `--oidc-issuer` differs from the discovery document's `issuer`, often by a trailing slash. Use the `curl` above. |
| The provider says the redirect URI is invalid | The URI registered there must equal `https://<host>/v1/auth/oidc/callback` exactly, with your public host and scheme. |

To try it on your own machine, use `make run` and the redirect URI
`http://127.0.0.1:8080/v1/auth/oidc/callback`.
