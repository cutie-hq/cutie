---
title: "AWS"
description: "A single EC2 node in a Canadian region, deployed with OpenTofu."
sidebar:
  order: 4
---

`Dockerfile` builds a distroless image. `deploy/tofu` is an OpenTofu module
for a single EC2 node in `ca-central-1` (Canadian data residency enforced by
variable validation) with an EBS data volume, Caddy TLS, and snapshot
shipping to an in-region S3 bucket.
