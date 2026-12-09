---
title: "Health and metrics"
description: "Liveness and readiness probes, Prometheus metrics, and the integrity check."
sidebar:
  order: 4
---

`qt serve` runs a second listener for operations, on `127.0.0.1:9090` by default
(`--internal-addr`, or `CUTIE_INTERNAL_ADDR`; empty disables it). It isn't
exposed by the Docker image or the Kubernetes Service. Keep it that way: it has
no authentication.

| Path | Answers |
|---|---|
| `/healthz` | `ok` when the process is up. Use it as a liveness probe. |
| `/readyz` | Ready for traffic. Use it as a readiness probe: it reports unavailable while the server is shutting down, or while a new server is waiting for the old one to release the data directory. |
| `/metrics` | Prometheus metrics. |
| `/debug/pprof/` | Go profiles, only with `--pprof`. |

For a container health check, `qt admin healthcheck` exits 0 when `/healthz`
answers. The Docker image runs it as its `HEALTHCHECK`.

## Metrics

The ones to graph:

- `cutie_http_request_duration_seconds`: request latency by route. Watch the
  99th percentile, which is what cutie is built to keep small.
- `cutie_commit_duration_seconds` and `cutie_commit_batch_commands`: the time
  to commit a batch of writes to disk, and how many writes shared it.
- `cutie_commit_errors_total`: should stay at zero. Alert on any increase.
- `cutie_events_total`: events written.
- `cutie_open_workspaces`: workspaces currently loaded in memory.

## Is the data sound?

`qt admin verify <workspace>` replays a workspace's log and checks it matches
what the server holds. It is read-only and safe to run beside a live server, so
run it from a schedule or after a restore or an unclean shutdown.
