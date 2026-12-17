---
title: "Import"
description: "qt import: bring a project's tickets from another workspace, server or local board, keeping their numbers."
sidebar:
  order: 4
---

`qt import` brings one project's tickets into a project of this workspace. It
keeps the parent tree, dependencies, labels, links, statuses and comments,
and it keeps **ticket numbers**: T-12 is still number 12 afterwards. Today it
reads cutie's own [JSON lines](/docs/reference/export/) (from `qt export`),
which is how a board moves between workspaces or servers.

```sh
qt export --project T -o board.jsonl              # on the source board
qt import board.jsonl --project T --dry-run       # on the destination: check, write nothing
qt import board.jsonl --project T --map-user anna=anna.k
```

`--project` names the destination project, and the tickets take its prefix.
Numbers are kept, so the destination project must have no tickets at or
above the source's lowest number. An empty project always works. If you keep
the same prefix, ids that bodies and comments mention ("see T-12") still
point at the right ticket. Under another prefix, that text is left as it is.

The import needs an **admin** token, because creating a ticket with a
chosen number is an admin operation. On a local board every caller is an
admin.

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
- **Reporter:** the importing token is the reporter. The original reporter
  is kept in the ticket's `meta.import.reporter`.
- **Comments** are posted by the importing token, with the original author
  and time on their first line: `From anna at 2026-12-02T10:30:00Z:`. A
  comment that was a stage's outcome says so there (`(outcome passed)`)
  instead of being marked as one, so it doesn't look like a new report.
- **Labels** come by name. On a workspace with strict labels, an admin
  creates any missing labels first; the import lists them.
- **Attachments** are not imported: the export holds only their metadata.
  The import reports how many it left out.

## What is refused, before anything is written

- a number at or below the destination project's highest ticket;
- a status with no mapping, or a `--map-user` target who isn't a member;
- a dependency or parent loop in the source (cutie refuses loops), with
  every loop named;
- missing labels on a workspace with strict labels.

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
refused batch), **run the same command again**: it skips the tickets that
landed and carries on from there. A finished import run again imports
nothing.

Tickets that point at a later ticket (a dependency on, or a link to, a higher
number) get that edge in the batch where the later ticket is created, so
`ready` is right when the import finishes.
