---
title: "Kubernetes"
description: "Run cutie on Kubernetes."
sidebar:
  order: 3
---

One replica on a node-local volume. For deploys with no failed requests, let
the new pod start beside the old one: `qt serve` waits for the data
directory's writer lock (`server.lock`), holding the requests it gets until
the old server has drained and exited, so the two never write at once (see
[`docs/design.md`](https://github.com/cutie-hq/cutie/blob/main/docs/design.md) §12, "Deploy hand-off").

```yaml
spec:
  replicas: 1
  strategy:
    type: RollingUpdate
    rollingUpdate: {maxSurge: 1, maxUnavailable: 0}
  template:
    spec:
      terminationGracePeriodSeconds: 20
      containers:
        - name: qt
          readinessProbe:            # 200 while serving or waiting to take over
            httpGet: {path: /readyz, port: 9090}
            periodSeconds: 1
            failureThreshold: 1
          livenessProbe:
            httpGet: {path: /healthz, port: 9090}
            periodSeconds: 15
            failureThreshold: 4
          lifecycle:
            preStop:
              sleep: {seconds: 3}    # keep serving while the ingress drops this pod
```

Both pods mount the same volume, so it must stay on one node (hostpath or
local volumes are). If the volume can only attach to one pod or moves
between nodes, use `strategy: Recreate` instead, which leaves a gap of a few
seconds. Use `Recreate` too to roll back to an image older than the writer
lock, which would not wait for it.
