---
title: "Sign in to cutie with Keycloak"
description: "Set up a Keycloak realm as cutie's OpenID Connect sign-in provider."
sidebar:
  hidden: true
---

Use a Keycloak realm to sign people in to cutie.

- **Issuer:** `https://<keycloak host>/realms/<realm>`. Older Keycloak versions
  add `/auth` before `/realms`.
- **`--oidc-name`:** `Keycloak`

## 1. Create the client

In the Keycloak admin console, in the realm your people belong to:

1. Go to **Clients → Create client**.
2. Set **Client type** to **OpenID Connect** and enter a **Client ID**, such as
   `cutie`. Go to the next step.
3. Turn **Client authentication** on, and leave **Standard flow** checked.
4. Under **Valid redirect URIs**, add `https://<your cutie host>/v1/auth/oidc/callback`, and save.
5. On the **Credentials** tab, copy the **Client secret**.

## 2. Start cutie with it

```sh
export CUTIE_OIDC_CLIENT_SECRET=<client secret>
qt serve --oidc-issuer https://<keycloak host>/realms/<realm> \
  --oidc-client-id cutie --oidc-name Keycloak
```

Then [invite](/docs/guides/oidc/) people by their Keycloak email.

## Check

Keycloak sets `email_verified` from the user's **Email verified** switch. Turn
it on for users, or have Keycloak require email verification, or those users
get the "not invited" page.

Keycloak's own guide: [Managing OpenID Connect clients](https://www.keycloak.org/docs/latest/server_admin/index.html#_oidc_clients).
