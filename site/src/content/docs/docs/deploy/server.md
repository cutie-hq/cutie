---
title: "Run a server"
description: "Start a workspace, mint a token and serve the API, MCP and the web UI."
sidebar:
  order: 1
---

```sh
bin/qt admin workspace add acme
bin/qt admin token add acme root --scope admin         # prints the token once
bin/qt serve --addr :8080                               # metrics on 127.0.0.1:9090 (--pprof adds /debug/pprof)
```
