---
title: "Sign in to cutie with Microsoft Entra ID"
description: "Microsoft Entra ID registration steps for cutie, and the known problem with its missing email_verified claim."
sidebar:
  hidden: true
---

:::caution[Known problem]
cutie refuses a first sign-in unless the ID token says `email_verified: true`,
and Microsoft Entra ID doesn't send that claim. Until that changes, Entra
users are most likely stopped at the "not invited" page. We haven't confirmed
this against a live tenant, and we are looking into it. If you need Entra
today, put a broker that can assert verified emails (Keycloak or authentik,
federated to Entra) in front of it.
:::

- **Issuer:** `https://login.microsoftonline.com/<tenant id>/v2.0`. Use your
  tenant's ID, not `common`.
- **`--oidc-name`:** `Microsoft`

## 1. Register the application

In the Microsoft Entra admin center:

1. Go to **App registrations → New registration**. Name it and choose
   **Single tenant only**.
2. Register it and copy the **Application (client) ID** and the **Directory
   (tenant) ID** from the Overview page.
3. Under **Authentication**, **Add a platform → Web**, and add `https://<your cutie host>/v1/auth/oidc/callback`
   as a redirect URI.
4. Under **Certificates & secrets**, create a client secret and copy its
   value.

## 2. Start cutie with it

```sh
export CUTIE_OIDC_CLIENT_SECRET=<client secret value>
qt serve --oidc-issuer https://login.microsoftonline.com/<tenant id>/v2.0 \
  --oidc-client-id <application id> --oidc-name Microsoft
```

## Check

Microsoft's token reference lists `xms_edov` and `verified_primary_email` as
optional claims, but no `email_verified`, and `email` itself must be requested
for managed users. Microsoft also warns against using the `email` claim to
decide who has access.

Microsoft's own guide: [Register an application](https://learn.microsoft.com/en-us/entra/identity-platform/quickstart-register-app).
