---
title: "Sign in to cutie with authentik"
description: "Set up authentik as cutie's OpenID Connect sign-in provider with an OAuth2/OpenID provider and application."
sidebar:
  hidden: true
---

Use an authentik instance to sign people in to cutie.

- **Issuer:** `https://<authentik host>/application/o/<application slug>/`,
  **with** a trailing slash
- **`--oidc-name`:** `authentik`

## 1. Create the provider and application

In the authentik admin interface, go to **Applications → Applications → New
Application** and create the application with a new provider:

1. Choose the **OAuth2/OpenID** provider type.
2. Set **Client type** to **Confidential**, and note the **Client ID** and
   **Client secret**.
3. Add `https://<your cutie host>/v1/auth/oidc/callback` under **Redirect URIs/Origins**, as an exact match. A `.` in a
   regular expression matches any character, so escape dots as `\.` if you use
   one.
4. Select a **Signing Key**. Without one authentik signs with HS256 and the
   client secret, which cutie can't verify.
5. Keep `openid`, `email` and `profile` among the scopes.
6. On the application, bind the groups or users who may sign in. With no
   bindings, every authentik user can.

Don't put a bot challenge in front of the OpenID configuration or JWKS
endpoints, or cutie can't validate tokens.

## 2. Start cutie with it

```sh
export CUTIE_OIDC_CLIENT_SECRET=<client secret>
qt serve --oidc-issuer https://<authentik host>/application/o/<slug>/ \
  --oidc-client-id <client id> --oidc-name authentik
```

Then [invite](/docs/guides/oidc/) people by their authentik email.

## Check

Since authentik 2025.10, `email_verified` is false unless you map it, and cutie
refuses a first sign-in without it. See authentik's page on verifying email
addresses to set it up.

authentik's own guide: [OAuth2 provider](https://docs.goauthentik.io/add-secure-apps/providers/oauth2/).
