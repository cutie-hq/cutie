---
title: "Sign in to cutie with GitLab"
description: "Set up GitLab.com or a self-managed GitLab as cutie's OpenID Connect sign-in provider."
sidebar:
  hidden: true
---

Use gitlab.com or your own GitLab instance as the sign-in provider. This is the
provider we have run cutie against end to end.

- **Issuer:** `https://gitlab.com`, or your instance's base URL with no
  trailing slash (`https://gitlab.example.com`)
- **`--oidc-name`:** `GitLab`

## 1. Create the application

In GitLab, create an OAuth application. Pick where it lives:

- **Instance-wide** (self-managed, as an admin): **Admin → Applications → New
  application**. Tick **Trusted** to skip the consent screen for your users.
- **A group:** the group's **Settings → Applications**.
- **Your user:** **Edit profile → Access → Applications → Add new
  application**.

Then:

1. Set the **Redirect URI** to `https://<your cutie host>/v1/auth/oidc/callback`.
2. Tick **Confidential**.
3. Select the scopes `openid`, `email` and `profile`.
4. Save, and copy the **Application ID** and the **Secret**. GitLab shows the
   secret only once. Renewing it later breaks the app until you update cutie.

## 2. Start cutie with it

```sh
export CUTIE_OIDC_CLIENT_SECRET=<secret>
qt serve --oidc-issuer https://gitlab.example.com \
  --oidc-client-id <application id> --oidc-name GitLab
```

Then [invite](/docs/guides/oidc/) people by the email on their GitLab account.

## Check

GitLab puts `email`, `email_verified` and `name` in the ID token when the
application has the `email` and `profile` scopes. A person whose email GitLab
hasn't verified gets the "not invited" page.

GitLab's own guide: [GitLab as an OpenID Connect identity provider](https://docs.gitlab.com/integration/openid_connect_provider/).
