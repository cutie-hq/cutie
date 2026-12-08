---
title: "Docker"
description: "Build and run the cutie image."
sidebar:
  order: 2
---

`make docker` builds `cutie:<git version>`: a distroless, non-root
image with the web UI embedded. The build stamps the short git commit
(`VERSION`, from `git describe --always --dirty`; pass `--build-arg
VERSION=...` when building without make, since `.git` is not in the build
context) into both `qt` and the UI. On the default branch CI tags each merge
`YYYY.MM.DD.N` (UTC date, N the nth release that day) and builds the image
as `<tag>+<short sha>`, also pushed as `:<tag>`; no manual tagging. `make build` and `make web` stamp it
too. The web UI shows the server's version at the bottom of the left rail
and under Settings → About, and flags a tab whose UI build differs from the
server's. Builds without git info report `dev`. All state is under `/data`:
SQLite (`system.db` plus one database per workspace under `tenants/`) and
attachment bytes under `blobs/` (`<workspace id>/<object[:2]>/<rest>`, one
randomly named object per attachment, nothing to configure); mount a host directory there. It must be a local
filesystem (SQLite WAL does not work over NFS/SMB). `qt serve` migrates both kinds of database on
open; an older `qt` refuses a database a newer one migrated, so roll back
by restoring a backup rather than by running the old binary.

Attachment bytes can live in S3 or an S3-compatible store (MinIO, Garage,
SeaweedFS, R2, ...) instead. `qt serve` uses S3 only when
`AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` are both set (only one set
is a startup error), and then needs:

- a bucket: `--blob-bucket` / `CUTIE_BLOB_BUCKET`, which must already exist
  (checked at startup);
- a region: `AWS_REGION`. S3-compatible servers usually accept any, such as
  `us-east-1`, but one must be set;
- for a non-AWS target, `AWS_ENDPOINT_URL` (for example `http://minio:9000`),
  and usually `--s3-path-style` / `CUTIE_S3_PATH_STYLE=1`.

Other `AWS_*` settings follow the AWS SDK's usual rules. Keys mirror the
directory layout (`<workspace id>/<object[:2]>/<rest>`). An upload is
spooled under `<data>/blobs-spool/` while it is hashed, then sent to the
bucket. The server logs which store it chose at startup. The container runs as uid/gid 1000, the first user on most
Linux hosts, so a directory you created works as-is (on macOS, Docker
Desktop ignores bind-mount ownership). If the directory belongs to someone
else, set `CUTIE_UID`/`CUTIE_GID` (Compose) or `--user`, or `chown 1000:1000` it.

With Compose, point `CUTIE_DATA_DIR` at the host directory (env or `.env`):

```sh
mkdir -p data && cp .env.example .env    # CUTIE_DATA_DIR=data/
docker compose up -d --build
docker compose run --rm qt admin workspace add acme
docker compose run --rm qt admin token add acme root --scope admin
CUTIE_URL=http://localhost:8080 CUTIE_TOKEN=cutie_... qt project add AUTH "Auth service"   # or in Settings
```

Compose publishes the API, MCP and UI on `127.0.0.1:8080` (`CUTIE_BIND`,
`CUTIE_PORT`); put a TLS proxy in front for anything beyond localhost. Metrics
and `/healthz` stay on the unpublished internal port 9090, and the image's
`HEALTHCHECK` probes it with `qt admin healthcheck`. Snapshots land in
`$CUTIE_DATA_DIR/backups`; ship them off the host. `run --rm` starts a one-off
container on the image's `qt` entrypoint against the same data directory
(about 0.3 s). It is a separate process from the server, so a
`qt admin token rm` (or `rotate`) takes effect within the server's 30 s auth
cache TTL rather than immediately.

Without Compose:

```sh
docker run -d --name cutie -p 127.0.0.1:8080:8080 \
  -v "$PWD/data:/data" cutie:latest
```
