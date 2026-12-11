---
title: "Sign in to cutie with Microsoft Entra ID"
description: "Set up Microsoft Entra ID as cutie's OpenID Connect sign-in provider, with the xms_edov optional claim that vouches for each email."
sidebar:
  hidden: true
---

Use your Microsoft Entra ID tenant to sign people in to cutie.

- **Issuer:** `https://login.microsoftonline.com/<tenant id>/v2.0`. Use your
  tenant's ID: `common` and `organizations` don't work, because their issuer
  is a template that never matches a token.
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
5. Under **Token configuration**, choose **Add optional claim**, pick the
   token type **ID**, and select `email` and `xms_edov`. If it offers to turn
   on the Microsoft Graph `email` permission, accept.

If **Add optional claim** doesn't list `xms_edov`, add both claims in the
**Manifest** instead:

```json
"optionalClaims": {
  "idToken": [
    { "name": "email" },
    { "name": "xms_edov" }
  ]
}
```

## 2. Start cutie with it

```sh
export CUTIE_OIDC_CLIENT_SECRET=<client secret value>
qt serve --oidc-issuer https://login.microsoftonline.com/<tenant id>/v2.0 \
  --oidc-client-id <application id> --oidc-name Microsoft
```

Then [invite](/docs/guides/oidc/) people by their Entra email.

## Why `xms_edov`

cutie lets a first sign-in claim an invite only when the provider vouches for
the email, so that nobody can take an invite by presenting someone else's
address. Most providers vouch with `email_verified: true`. Entra never sends
that claim. Its `xms_edov: true` says something narrower: the email's domain
is verified by the user's home tenant. It doesn't prove the user controls that
particular address. cutie accepts it anyway, because in that tenant a user
can't set their own email: an administrator assigns it. So the guarantee is
"your tenant's administrators vouch for the address", which is the trust you
already place in Entra as your sign-in provider. No cutie setting is needed.

People whose email Entra can't vouch for still get "not invited":

- members whose email is on a domain your tenant hasn't verified;
- guests from SAML/WS-Fed or Facebook accounts, which Microsoft says never
  have a verified domain.

## Check

We haven't run this against a live tenant yet. If a first sign-in ends at "not
invited", decode the ID token and look for `email` and `xms_edov: true`. Without `email`, Entra doesn't send
`xms_edov` either. Try a member of your tenant first, then a guest.

Microsoft's own guides: [Register an application](https://learn.microsoft.com/en-us/entra/identity-platform/quickstart-register-app)
and [Optional claims reference](https://learn.microsoft.com/en-us/entra/identity-platform/optional-claims-reference).
