# Security policy

## Reporting a vulnerability

Please report vulnerabilities **privately**, and do not open a public issue
or pull request for one.

Use GitHub's private vulnerability reporting: on the repository, open the
**Security** tab and choose **Report a vulnerability**. Include what you
found, the version or commit, and steps to reproduce.

You can expect an acknowledgement within a few business days. cutie is
maintained by one person, so please be patient. We will keep you updated
while we fix it, and credit you in the advisory if you want that.

Please give us reasonable time to ship a fix before you disclose publicly.

## Supported versions

Only the latest release, and `main`, get security fixes. Releases are semver
tags (`vX.Y.Z`); the `:edge` image is `main`.

## What is in scope

- The server (`qt serve`): the HTTP API, `/v1/ws`, `/mcp`, and the watch
  and changes streams.
- Authentication and authorization: bearer tokens and their scopes, browser
  sessions, OIDC sign-in, CLI device login, CI token exchange, and the
  local-board Unix socket.
- The CLI (`qt`), including `qt mcp setup`, and the embedded web UI.
- Anything that lets one workspace read or change another's data, or lets a
  token do more than its scope allows.

## What is not

- Findings that need an already-compromised host or admin token.
- Exposing a server to a network without TLS or a hardened setup. `qt serve`
  listens on `:8080` (all interfaces) by default; put it behind TLS and
  restrict access as the
  [deploy docs](site/src/content/docs/docs/deploy/docker.mdx) describe.
- Enabling `--insecure-token-minting` and then relying on tokens not
  minting tokens. That flag exists to turn the protection off.
- Denial of service by volume alone, and reports from automated scanners
  with no demonstrated impact.

## Secrets

cutie tokens look like `cutie_...` and are stored as SHA-256 hashes. If you
find a real token or key committed to this repository, report it the same
way.
