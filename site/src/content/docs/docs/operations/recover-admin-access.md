---
title: "Recover admin access"
description: "Get back in when the admin token is lost or revoked, or no one can sign in."
sidebar:
  order: 2
---

Whoever can run `qt admin` on the server's host owns the data directory and can
always get back in: `qt admin` works on the files directly, with the server
running or stopped, and needs no token. So losing the last admin token, or the
last admin's sign-in, is a command, not a rebuild.

## Mint a new admin token

```sh
qt admin token add acme you --scope admin        # prints the token once
```

In Docker, run it beside the server (the image already points `CUTIE_DATA` at
`/data`):

```sh
docker exec cutie qt admin token add acme you --scope admin
```

A new token works at once: use it with `qt auth login`, in the web UI's sign-in
page, or anywhere a token goes.

## Replace a token you suspect is leaked

```sh
qt admin token ls acme                    # find its id
qt admin token rotate acme 4b8901216809   # a new secret, same principal and scope
```

`rotate` revokes the old secret and mints the new one in a single step, and
leaves membership, assignments and leases alone. Use it rather than `rm` and
then `add`. A revoked token stops working
within the server's 30 second auth cache, not at the instant you run it.

## No one can sign in through the identity provider

If sign-in is broken, say after the provider's client secret changed or an
admin's email changed, mint an admin token as above, then fix the server's
`--oidc-*` settings and restart. To let an admin in who has no invite:

```sh
qt admin invite add acme anna@example.com --scope admin
```

The invite binds to that email on their first sign-in. See
[Sign in with an identity provider](/docs/guides/oidc/).

## Why the guards don't stop you

Through the API, cutie refuses to remove the last admin, or yourself, so a
person can't lock a workspace by accident. `qt admin` doesn't run those checks.
Revoking every admin token leaves the server up and the workspace intact, and it
says so for each principal left without a credential.
Remove them from the workspace with `qt member rm <principal>` as an admin when
you want them gone.
