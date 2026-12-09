---
title: "Sign in to cutie with Google"
description: "Set up Google as cutie's OpenID Connect sign-in provider with a Google Cloud OAuth client."
sidebar:
  hidden: true
---

Use Google accounts to sign in to cutie, either any Google account you invite
or only your own Google Workspace organisation.

- **Issuer:** `https://accounts.google.com`
- **`--oidc-name`:** `Google`

## 1. Create the OAuth client

In the [Google Cloud console](https://console.cloud.google.com/):

1. Create a project, or pick one.
2. Set up the OAuth consent screen (Google now calls this the Google Auth
   platform). Choose **Internal** if everyone who signs in is in your Google
   Workspace organisation, which keeps other Google accounts out. Choose
   **External** otherwise.
3. Under **Credentials**, choose **Create credentials → OAuth client ID** and
   set the application type to **Web application**.
4. Add `https://<your cutie host>/v1/auth/oidc/callback` under **Authorized redirect URIs**.
5. Copy the **Client ID** and **Client secret**.

Google accepts `http` redirect URIs only for `localhost`, so a real server
needs https.

## 2. Start cutie with it

```sh
export CUTIE_OIDC_CLIENT_SECRET=<client secret>
qt serve --oidc-issuer https://accounts.google.com \
  --oidc-client-id <client id>.apps.googleusercontent.com --oidc-name Google
```

Then [invite](/docs/guides/oidc/) people by their Google email.

## Check

Google's ID tokens carry `email` and `email_verified` when the `email` scope is
requested, which cutie does. An External app in testing mode lets only the test
users you list sign in.

Google's own guide: [OpenID Connect](https://developers.google.com/identity/openid-connect/openid-connect).
