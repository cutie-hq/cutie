---
title: "Sign in to cutie with Auth0"
description: "Set up Auth0 as cutie's OpenID Connect sign-in provider with a regular web application."
sidebar:
  hidden: true
---

Use an Auth0 tenant to sign people in to cutie.

- **Issuer:** `https://<tenant>.<region>.auth0.com/`, **with** a trailing slash.
  If you use a custom domain, it is that domain instead.
- **`--oidc-name`:** `Auth0`

## 1. Create the application

In the Auth0 Dashboard:

1. Go to **Applications → Applications → Create Application**.
2. Name it, choose **Regular Web Applications**, and click **Create**.
3. On the **Settings** tab, add `https://<your cutie host>/v1/auth/oidc/callback` to **Allowed Callback URLs**, and
   save.
4. Copy the **Domain**, **Client ID** and **Client Secret** from the same tab.
5. On the **Connections** tab, enable the connections your people use. A user
   can't sign in through a connection the application hasn't enabled.

## 2. Start cutie with it

```sh
export CUTIE_OIDC_CLIENT_SECRET=<client secret>
qt serve --oidc-issuer https://<tenant>.<region>.auth0.com/ \
  --oidc-client-id <client id> --oidc-name Auth0
```

The trailing slash matters: Auth0 reports its issuer with one, and cutie
compares it exactly. Check with the `curl` command on the
[overview](/docs/guides/oidc/).

Then [invite](/docs/guides/oidc/) people by their Auth0 email.

## Check

The ID token needs `email_verified: true`. For Auth0 database users that is
false until they verify their email, so a new user who hasn't verified gets the
"not invited" page.

Auth0's own guide: [Register a regular web application](https://auth0.com/docs/get-started/auth0-overview/create-applications/regular-web-apps).
