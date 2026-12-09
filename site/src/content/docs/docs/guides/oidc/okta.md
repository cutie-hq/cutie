---
title: "Sign in to cutie with Okta"
description: "Set up Okta as cutie's OpenID Connect sign-in provider with a web application integration."
sidebar:
  hidden: true
---

Use your Okta org to sign people in to cutie.

- **Issuer:** `https://<your Okta domain>` for the org authorization server, or
  `https://<your Okta domain>/oauth2/default` for the default custom one
  (custom authorization servers need Okta's API Access Management)
- **`--oidc-name`:** `Okta`

## 1. Create the app integration

In the Okta Admin Console:

1. Go to **Applications → Applications → Create App Integration**.
2. Choose **OIDC - OpenID Connect**, then the application type **Web
   Application**, then **Next**. If Okta offers a choice of experience, choose
   the Classic one.
3. Give it a name. Leave the grant type at **Authorization Code**.
4. Under **Sign-in redirect URIs**, add `https://<your cutie host>/v1/auth/oidc/callback`.
5. Under **Assignments**, choose who may sign in: everyone in the org, or
   selected groups. Anyone who isn't assigned is blocked by Okta before cutie
   sees them.
6. Save. On the **General** tab, under **Client Credentials**, copy the
   **Client ID** and **Client secret**.

## 2. Start cutie with it

Get the issuer from the discovery document of the server you registered with
(`https://<your Okta domain>/.well-known/openid-configuration`, or the same
path under `/oauth2/default`), then:

```sh
export CUTIE_OIDC_CLIENT_SECRET=<client secret>
qt serve --oidc-issuer <issuer> --oidc-client-id <client id> --oidc-name Okta
```

Then [invite](/docs/guides/oidc/) people by their Okta email.

## Check

The ID token needs `email` and `email_verified: true`. We haven't confirmed
Okta's defaults here, so if sign-in ends at "not invited", decode the ID token
and look for both claims.

Okta's own guide: [Create OIDC app integrations](https://help.okta.com/oie/en-us/content/topics/apps/apps_app_integration_wizard_oidc.htm).
