---
title: "Verify, load and chaos testing"
description: "For contributors: replay the event log, load a server with agents, inject faults and run the search eval."
sidebar:
  order: 1
---

These are the checks contributors run against a change, from a source checkout
(`make build` makes `bin/qt`, `bin/qtload` and `bin/qtchaos`). They aren't
needed to run cutie. To check a live server's data, see
[Backup and restore](/docs/operations/backup-and-restore/), which covers
`qt admin verify`.

```sh
bin/qtload -url http://localhost:8080 -token $ADMIN_TOKEN -data ./data -agents 32 -tickets 5000 -chain 5
                           # mints its agents with qt admin token add in the server's data dir
bin/qt admin verify acme   # event replay == stored projections

# Chaos (Linux and macOS only): SIGKILL/SIGTERM/SIGSTOP the server and drop/truncate/slow connections
# while agents, an SSE watcher and a change-feed follower run; then check no
# acked write was lost or duplicated, the feed is gap-free, the follower
# matches the server and verify passes.
bin/qtchaos -duration 60s                  # also: -sync normal, -lock, -seed N
                                           # the temp work dir is removed on PASS and
                                           # kept (path printed) on FAIL or with -keep
bin/qtchaos -scenario restore              # server restored from an older backup

# Search relevance: replay blind agent queries over a fixed 20k-ticket corpus
# and compare with the recorded baseline (on demand; docs/design.md §12).
make eval-search                           # EVALFLAGS=-update records a new baseline
```
