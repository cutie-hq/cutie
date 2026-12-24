---
title: "Configuration"
description: "Environment variables and flags for qt and qt serve."
sidebar:
  order: 4
---

Every `qt serve` flag has an environment variable, shown below, and a flag
overrides the environment. The full flag text, with defaults, is in the
[CLI reference](/docs/reference/cli/#qt-serve).

## Client

These are read by `qt` and `qt mcp` when talking to a server or board.

| Variable | Meaning |
|---|---|
| `CUTIE_URL` | The server's URL. Overrides the login saved by `qt auth login`. |
| `CUTIE_TOKEN` | The bearer token (`cutie_...`). Overrides the saved login. |
| `CUTIE_AS` | Local boards: the name you act as, for leases and comments. Defaults to `$USER`. |
| `CUTIE_DB` | Path to a local board's database, when it isn't the `.cutie/db` found from here. |

The login lives in `~/.config/cutie/config.json` (mode 0600).

## Server

| Variable | Flag | Meaning |
|---|---|---|
| `CUTIE_ADDR` | `--addr` | Public listen address. Default `:8080`. |
| `CUTIE_INTERNAL_ADDR` | `--internal-addr` | Metrics and pprof listener. Default `127.0.0.1:9090`. Empty disables it. |
| `CUTIE_DATA` | `--data` | Data directory. Default `./data`. |
| `CUTIE_SYNC` | `--sync` | Durability: `full` (fsync per commit, survives power loss) or `normal` (survives a process crash only). Default `full`. |
| `CUTIE_LOG_LEVEL` | `--log-level` | `debug`, `info`, `warn` or `error`. |
| `CUTIE_NO_UI` | `--no-ui` | Don't serve the web admin at `/`. |
| `CUTIE_PPROF` | `--pprof` | Serve `/debug/pprof` on the internal listener (unauthenticated). |
| `CUTIE_BACKUP_DIR` | `--backup-dir` | Write periodic consistent snapshots here. See also `--backup-every` and `--backup-keep`. |
| `CUTIE_TRUSTED_PROXY` | `--trusted-proxy` | Trust the last `X-Forwarded-For` hop as the client's address, the one shown when someone approves a device sign-in. Set it only behind a reverse proxy that sets that header. Off, the connection's address is used. |
| `CUTIE_HANDOFF_HOLD` | `--handoff-hold` | While another server holds the data directory, hold requests this long for it to hand over. The hand-off isn't supported on Windows: it starts with SIGTERM to the old server, which Windows can't send. |

### Sign-in

| Variable | Flag | Meaning |
|---|---|---|
| `CUTIE_OIDC_ISSUER` | `--oidc-issuer` | The OpenID Connect issuer URL. |
| `CUTIE_OIDC_CLIENT_ID` | `--oidc-client-id` | The client id. |
| `CUTIE_OIDC_CLIENT_SECRET` | none | The client secret. Environment only, never a flag. |
| `CUTIE_OIDC_NAME` | `--oidc-name` | The provider's name on the sign-in button. |
| `CUTIE_INSECURE_TOKEN_MINTING` | `--insecure-token-minting` | Let a token, or a browser signed in with one, mint tokens. A leaked token's tokens then outlive its revocation. Leave it off unless you have no OIDC. |
| `CUTIE_CI_ISSUERS` | `--ci-issuer` | Self-hosted CI providers whose OIDC tokens trust policies may name. Comma-separated. |

See [Sign in with an identity provider](/docs/guides/oidc/) and
[CI without stored secrets](/docs/guides/ci-without-secrets/).

### Attachments and webhooks

| Variable | Flag | Meaning |
|---|---|---|
| `CUTIE_BLOB_BUCKET` | `--blob-bucket` | S3 bucket for attachment bytes. Used when `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` are set. |
| `CUTIE_S3_PATH_STYLE` | `--s3-path-style` | Address the bucket path-style, as most S3-compatible servers need. |
| `CUTIE_HOOKS_ALLOW_PRIVATE` | `--hooks-allow-private` | Let webhooks reach loopback and private addresses, for example a self-hosted GitLab on your LAN. |

See [Docker](/docs/deploy/docker/) for storage and
[Outbound webhooks](/docs/guides/webhooks/).

## In CI

| Variable | Meaning |
|---|---|
| `CUTIE_ID_TOKEN` | The job's OIDC token, when the CI system doesn't provide one the usual way (GitLab `id_tokens`). |
| `CUTIE_AUDIENCE` | The audience to request for the job's token. Defaults to the server's origin. |
| `CUTIE_WORKSPACE` | The workspace to act in. |
