---
title: "Import"
description: "qt import: bring a project's tickets from another workspace, server or local board, keeping their numbers."
sidebar:
  order: 4
---

`qt import` brings one project's tickets into a project of this workspace. It
keeps the parent tree, dependencies, labels, links, statuses and comments,
and it keeps **ticket numbers**: T-12 is still number 12 afterwards. It
reads cutie's JSON lines: what [`qt export`](/docs/reference/export/) writes,
which is how a board moves between workspaces or servers, or a file you (or
an agent) write from another tracker, in the [input format](#input-format)
below.

```sh
qt export --project T -o board.jsonl              # on the source board
qt import board.jsonl --project T --dry-run       # on the destination: check, write nothing
qt import board.jsonl --project T --map-user anna=anna.k
```

In a repo with a [local board](/docs/guides/local-boards/), `qt` talks to
that board: `qt --global import` sends the import to your login's server
instead.

`--project` names the destination project, and the tickets take its prefix.
The project must exist: on a new server, create it first with
`qt project add T "Main"` (`qt --global project add T "Main"` in a repo
with a local board).
Numbers are kept, so the destination project must have no tickets at or
above the source's lowest number. Numbers never collide in a project that
has never had tickets; one whose tickets were deleted still keeps their
numbers used (see [below](#what-is-refused-before-anything-is-written)). If you keep
the same prefix, ids that bodies and comments mention ("see T-12") still
point at the right ticket. Under another prefix, that text is left as it is.

The import needs an **admin** token, because creating a ticket with a
chosen number is an admin operation. On a local board every caller is an
admin. Below, *the importer* is whoever runs `qt import`: the token's owner,
or on a local board the `--as` name (by default `$USER`).

| Flag | |
|---|---|
| `--project` | the destination project's prefix (required) |
| `--map-status` | `source=destination` status, repeated or comma separated |
| `--map-user` | `source=member` to assign, or `source=-` to leave unassigned |
| `--dry-run` | run every check and print the counts and mappings, write nothing |
| `--format` | `jsonl` (the default and, for now, the only format) |

The file holds one project: a file that holds several is refused, so export
with `qt export --project <PREFIX>`. A file argument of `-` (or none) reads
stdin.

## Input format

One JSON object per line, one ticket per object. Only `id` and `title` are
required, so a minimal file is:

```json
{"id":"T-1","title":"Set up the repo"}
{"id":"T-2","title":"Write the API","depends_on":["T-1"],"labels":["area:api"],"priority":1}
{"id":"T-3","title":"Ship it","category":"done","comments":[{"author":"anna","body":"Released"}]}
```

`qt export`'s lines are a superset, so the same file works both ways. Field
names are checked strictly: an unknown field (a typo such as `depends`)
stops the import and names its line, before anything is written.

| Field | When absent | |
|---|---|---|
| `id` | required | `PREFIX-NUMBER`, e.g. `T-12`. The number is kept; the prefix is replaced by `--project`'s. Every line has the same prefix, and no number repeats |
| `title` | required | |
| `body` | empty | Markdown |
| `status` | see `category` | a status name, mapped as [below](#mapping) |
| `category` | | `todo`, `active`, `done` or `cancelled`. Without a `status`, the ticket gets the only status of that category; if there are several, the import stops until you give a `status` or map the category, e.g. `--map-status '(active)=in_review'`. With neither, it gets the workspace's ready status (where a new ticket goes) |
| `priority` | 2 | 0–3, 0 most urgent |
| `assignee` | unassigned | a person, mapped as [below](#mapping) |
| `reporter` | the importer | a person, kept as written or mapped as [below](#mapping) |
| `labels` | none | `key:value` names |
| `parent` | none | the `id` of another line |
| `depends_on` | none | `id`s of other lines |
| `links` | none | `{"type":"relates","id":"T-4"}` for another line, `{"type":"mr","url":"https://..."}` for a URL |
| `meta` | none | a JSON object |
| `created_at` | the time of the import | RFC 3339, not in the future or before 1970; the ticket keeps it, and a re-run uses it to tell sources apart, so give it when two files may share ids |
| `comments` | none | oldest first, `{"author","body","created_at","outcome"}`; only `body` is required. Without an author or time, the comment is the importer's, at the time of the import |

`id`s that `parent`, `depends_on` and `links` name can come later in the
file. `updated_at`, attachment metadata (`attachments`) and a comment's
`id` are accepted, so `qt export`'s lines import as they are, but they
aren't imported.

## Mapping

- **Statuses** map by name. A status this workspace doesn't have maps to the
  status of the same category (todo, active, done, cancelled) when there is
  exactly one, as there usually is for done and cancelled. Any other status
  stops the import with a list; map it with `--map-status triage=backlog`.
- **People:** an assignee who is a member here stays assigned. Map anyone
  else with `--map-user`. Anyone left unmapped is reported and their tickets
  are left unassigned, never assigned to someone made up. A
  [local board](/docs/guides/local-boards/)'s people are its `--as` names,
  which are not members of a server, so map them.
- **Attribution is kept.** A ticket keeps its reporter and creation time,
  and each comment keeps its author and time. They needn't be members:
  people leave, and a local board's names are agents. `--map-user` maps
  them too, and an unmapped name stays as written. Map names onto members
  where you can: an unmapped name matches no account, so "reported by me"
  and similar filters don't find those tickets for anyone. The ticket's
  history still shows the import as done by the importer, at the time of
  the import.
- **Outcomes:** a comment that was a stage's outcome says so in its text
  (`Outcome: passed`) instead of being marked as one, so it doesn't look
  like a new report.
- **Labels** come by name. On a workspace with strict labels, an admin
  creates any missing labels first; the import lists them.
- **Attachments** are not imported: the export holds only their metadata.
  The import reports how many it left out.

## What is refused, before anything is written

- a number at or below the destination project's highest ticket;
- a status with no mapping, or a `--map-user` target who isn't a member;
- a dependency or parent loop in the source (cutie refuses loops), with
  every loop named;
- missing labels on a workspace with strict labels;
- a title, body, comment or `meta` larger than cutie takes (a comment's
  `Outcome:` line and `meta.import` count), or a number above 10,000,000;
- a blank title, a `created_at` in the future or before 1970, or a reporter
  or comment author that is `me`, `-`, over 64 characters or holds control
  characters.

A parent, dependency or link to a ticket that isn't in the file (another
project, or one a filtered export left out) is dropped and listed under
"left out".

Run `--dry-run` first: it prints what would be imported, the status and
user mappings, and what is left out. It can't see numbers freed by tickets
deleted in the destination. If the source uses one of those, the import
fails on its first ticket and writes nothing, listing the tickets that
collide.

## Resuming

A large import goes in several batches of at most 500 operations each, in
ascending number order, and each batch is all or nothing. Every imported
ticket records where it came from in `meta.import` (`source`, `id`,
`created_at`). If an import stops partway (a dropped connection, a
refused batch), fix what the error names if it is in the file, then **run
the same command again**: it skips the tickets that landed and carries on
from there. A finished import run again imports nothing.

Tickets that point at a later ticket (a dependency on, or a link to, a higher
number) get that edge in the batch where the later ticket is created, so
`ready` is right when the import finishes.
