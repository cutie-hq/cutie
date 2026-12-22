---
title: "Export"
description: "qt export: every ticket as JSON lines (lossless) or CSV."
sidebar:
  order: 5
---

`qt export` writes a workspace's tickets in one request, with no paging: the
whole workspace by default, or one project and some statuses. Read scope is
enough.

```sh
qt export -o board.jsonl                    # every ticket, every field
qt export --project AUTH -s todo,in_progress --format csv -o open.csv
qt export | jq -r 'select(.category == "todo") | .id'
```

| Flag | Default | |
|---|---|---|
| `--project` | every project | one project's prefix; `*` also means every project |
| `-s`, `--status` | every status | status names, repeated or comma separated |
| `--format` | `jsonl` | `jsonl` or `csv` |
| `-o`, `--output` | stdout | a file, readable only by you (mode 0600), replaced only when the export succeeds |

It is `GET /v1/export` with the same `project`, `status` and `format` query
parameters, which you can also call with `curl`:

```sh
curl -sH "Authorization: Bearer $CUTIE_TOKEN" "$CUTIE_URL/v1/export?project=AUTH" -o auth.jsonl
```

The response streams. A bad format or an unknown project or status is a normal
JSON error. A failure partway through cuts the response short, so `qt export`
fails and leaves no file behind instead of writing part of one.

## JSON lines

JSON lines (`application/x-ndjson`) is the lossless format, meant for moving a
board to another workspace or server with [`qt import`](/docs/guides/import/). Each line is one ticket in creation
order, in the same shape as a ticket read (`qt get --json`). As everywhere in
cutie, empty fields are left out.

| Field | |
|---|---|
| `id` | e.g. `AUTH-12`; the prefix is the project |
| `title`, `body` | |
| `status`, `category` | the status by name, and its category (`todo`, `active`, `done`, `cancelled`) for mapping it onto another workspace's statuses |
| `priority` | 0–3, 0 most urgent; always present |
| `assignee`, `reporter` | principals |
| `labels` | `key:value` names |
| `parent`, `depends_on` | ticket ids |
| `links` | `{type, id}` for a ticket, `{type, url}` for a URL |
| `meta` | free-form JSON |
| `created_at`, `updated_at` | RFC 3339 times |
| `comments` | `{id, author, body, outcome, created_at}`, oldest first; `outcome` (`passed` or `failed`) only on a stage's result |
| `attachments` | metadata: `{id, name, size, content_type, sha256, author, created_at}` |

```json
{"id":"T-2","title":"Session API","status":"todo","category":"todo","reporter":"anna","priority":1,"labels":["area:api"],"body":"Done when: ...","parent":"T-1","depends_on":["T-3"],"created_at":"2026-12-01T09:00:00Z","updated_at":"2026-12-02T10:30:00Z","comments":[{"id":7,"author":"agent-1","body":"Blocked on the token store","created_at":"2026-12-02T10:30:00Z"}]}
```

Fields that are computed or that only matter while work is going on are left
out, because an import works them out again: `ready`, `blocked_by`, `unblocks`,
`children`, `lease` and `version`. `parent`, `depends_on` and links can name a
ticket that comes later in the file.

The export doesn't include attachment bytes. They are in the server's blob
store, so keep them with a [backup](/docs/operations/backup-and-restore/), or
download them one at a time with `qt attachment get`.

## CSV

`--format csv` (`text/csv`) is for spreadsheets. It has a header row and one row
per ticket, with no comments and no attachments:

`id, title, status, category, priority, assignee, reporter, labels, parent, depends_on, links, meta, created_at, updated_at, body`

`labels` and `depends_on` are joined with commas. `links` are `type=target`,
separated by spaces (for example `relates=T-1 mr=https://...`). `meta` is its
JSON. A spreadsheet would run a cell that starts with `=`, `+`, `-` or `@` as a
formula (CSV injection), so cutie puts an apostrophe in front of such a cell.
A Markdown list in a body (`- item`) gets one too. Use JSON lines when you need
the exact text.
