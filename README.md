# quick-ticket

A hosted, headless ticketing service for teams of agents. Small schema,
dependency-driven scheduling, atomic claims with leases, and very low
latency. Design: [`docs/design.md`](docs/design.md).

## Build & test

Requires Go 1.25+ and a C compiler (CGO for `mattn/go-sqlite3`; FTS5 is
enabled with the `sqlite_fts5` build tag, which the Makefile sets).

```sh
make build     # bin/qtd (server), bin/qt (CLI, no CGO), bin/qtload, bin/qtchaos
make test      # go test -race ./...
```

## Run

```sh
bin/qtd admin create-workspace acme
bin/qtd admin create-token acme root --scope admin      # prints the token once
bin/qtd serve --addr :8080                               # metrics on 127.0.0.1:9090 (--pprof adds /debug/pprof)
```

```sh
export QT_URL=http://localhost:8080 QT_TOKEN=qt_…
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

## Load & correctness

```sh
bin/qtload -url http://localhost:8080 -token $ADMIN_TOKEN -agents 32 -tickets 5000 -chain 5
bin/qtd admin verify acme   # event replay == stored projections

# Chaos: SIGKILL/SIGTERM/SIGSTOP qtd, drop/truncate/slow connections and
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
