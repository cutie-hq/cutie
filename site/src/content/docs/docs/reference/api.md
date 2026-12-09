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

The [API explorer](/docs/reference/api-explorer/) shows every operation, its
parameters and bodies, and the responses, drawn from that same document. It is
for reading: it can't call a server, because a browser on the docs site is a
different origin and cutie's API sends no CORS headers. To try a call, use
`curl` or `qt`. Any other OpenAPI 3.1 viewer reads the document too. Fetch it
from your own server, or load the file into Swagger UI, Scalar, Redoc or
Postman:

```sh
curl -s $CUTIE_URL/v1/openapi.json -o cutie-openapi.json
```

It declares two security schemes: `bearer` (a `cutie_...` token) and `session`
(the browser's cookie).

`GET /v1/labels` lists labels with usage counts; narrow it with repeatable
`in` / `not_in` patterns (an exact name, `key:*`, or a trailing `*` prefix),
e.g. `/v1/labels?in=sprint:*&not_in=sprint:old`. `not_in` wins on overlap.
Over MCP, `list_labels(in, not_in)` does the same.
