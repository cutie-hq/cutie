---
title: "Verify, load and chaos testing"
description: "Replay the event log, load a server with agents, and inject faults."
sidebar:
  order: 1
---

```sh
bin/qtload -url http://localhost:8080 -token $ADMIN_TOKEN -data ./data -agents 32 -tickets 5000 -chain 5
                           # mints its agents with qt admin token add in the server's data dir
bin/qt admin verify acme   # event replay == stored projections

# Chaos: SIGKILL/SIGTERM/SIGSTOP the server and drop/truncate/slow connections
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
