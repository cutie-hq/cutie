---
title: "HTTP API"
description: "The OpenAPI document, labels and other API notes."
sidebar:
  order: 3
---

The HTTP API is described by an OpenAPI 3.1 document generated from the
code: `GET /v1/openapi.json`, also committed as
[`docs/openapi.json`](https://github.com/cutie-hq/cutie/blob/main/docs/openapi.json). After changing a route or a
request/response type, run `make openapi` (it also regenerates the web UI's
TypeScript types); `make test` fails while the committed spec is stale.

`GET /v1/labels` lists labels with usage counts; narrow it with repeatable
`in` / `not_in` patterns (an exact name, `key:*`, or a trailing `*` prefix),
e.g. `/v1/labels?in=sprint:*&not_in=sprint:old`. `not_in` wins on overlap.
Over MCP, `list_labels(in, not_in)` does the same.
