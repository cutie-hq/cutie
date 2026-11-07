# quick-ticket

A hosted, headless ticketing service for teams of agents. Small schema,
dependency-driven scheduling, atomic claims with leases, and very low
latency. Design: [`docs/design.md`](docs/design.md).

## Build & test

Requires Go 1.25+ and a C compiler (CGO for `mattn/go-sqlite3`; FTS5 is
enabled with the `sqlite_fts5` build tag, which the Makefile sets).

```sh
make build     # bin/qt (CLI + server + admin), bin/qtload, bin/qtchaos, bin/qtsim
make test      # go test -race ./...
make release   # make web + make build: a qt binary with the web UI inside (needs Node 22)
```

## Run

```sh
bin/qt admin create-workspace acme
bin/qt admin create-token acme root --scope admin      # prints the token once
bin/qt serve --addr :8080                               # metrics on 127.0.0.1:9090 (--pprof adds /debug/pprof)
```

```sh
export QT_URL=http://localhost:8080 QT_TOKEN=qt_...
qt new "Token store" -l area:auth
qt new "Session API" -l area:auth -d T-1
qt claim                 # leases T-1 (T-2 is blocked)
qt done T-1              # → "unblocked": ["T-2"]
qt plan T-1 ; qt ls --ready ; qt watch
qt sync &                # local replica: get/ls/plan skip the network
```

MCP (streamable HTTP) is served at `/mcp` with the same bearer token:

```sh
claude mcp add --transport http quick-ticket http://localhost:8080/mcp \
  --header "Authorization: Bearer $QT_TOKEN"
```

The HTTP API is described by an OpenAPI 3.1 document generated from the
code: `GET /v1/openapi.json`, also committed as
[`docs/openapi.json`](docs/openapi.json). After changing a route or a
request/response type, run `make openapi` (it also regenerates the web UI's
TypeScript types); `make test` fails while the committed spec is stale.

## Web UI

A board and list view of a workspace, live over a WebSocket. `qt serve`
hosts it at `/` when the binary was built with `make web` (or `make release`;
the Docker image always includes it). Open it, paste a token on the sign-in
page, and the server swaps it for an HttpOnly session cookie. A `read` token
gives a view-only board; changing statuses needs `admin`.

Development, with hot reload against a real server:

```sh
make dev          # qt serve + bin/qtsim (5,000 tickets, six paced agents) + Vite on :5180
                  # QT_DEV_SPEED=5 speeds the agents up; data lives in data/dev
cd web && npm run dev:mock   # the UI alone, on an in-browser simulator (no server)
```

Behind a reverse proxy, keep the browser's `Host` header (Caddy does by
default; nginx: `proxy_set_header Host $host`) and allow WebSocket upgrades
on `/v1/ws`.

## Load & correctness

```sh
bin/qtload -url http://localhost:8080 -token $ADMIN_TOKEN -agents 32 -tickets 5000 -chain 5
bin/qt admin verify acme   # event replay == stored projections

# Chaos: SIGKILL/SIGTERM/SIGSTOP the server, drop/truncate/slow connections and
# tear the replica's cache while agents, an SSE watcher and a replica run;
# then check no acked write was lost or duplicated, the feed is gap-free,
# the replica matches the server and verify passes.
bin/qtchaos -duration 60s                  # also: -sync normal, -lock, -seed N
bin/qtchaos -scenario restore              # server restored from an older backup
```

## Deploy

`Dockerfile` builds a distroless image. `deploy/tofu` is an OpenTofu module
for a single EC2 node in `ca-central-1` (Canadian data residency enforced by
variable validation) with an EBS data volume, Caddy TLS, and snapshot
shipping to an in-region S3 bucket.
