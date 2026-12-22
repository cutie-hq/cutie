---
title: "MCP tools"
description: "The tools cutie serves over MCP, at /mcp or through qt mcp."
sidebar:
  order: 2
---

cutie serves MCP over streamable HTTP at `/mcp` (bearer-only) and over stdio
with `qt mcp`. See [Connect your agents](/docs/guides/connect-agents/) to
register it. Responses are terse: absent fields are empty or false, and most
reads take a `fields` argument to ask for more (`+body`, `+attachments`, `all`).
Only `get_ticket` has a `comments` field (`+comments`, or as part of `all`);
`ticket_history` returns comments as events.

## Working a ticket

| Tool | What it does |
|---|---|
| `claim_next` | Atomically leases the most urgent, oldest claimable ticket and returns its full spec. Returns `{ticket: null}` when nothing is claimable. |
| `claim` | Leases every named ticket, all or none, in whatever status it is in. If any can't be claimed, nothing is leased and each reason is returned. |
| `heartbeat` | Extends your lease by its own length (the `ttl` it was claimed with). |
| `release` | Gives up your lease without changing status. |
| `advance` | Hands a ticket to the next status, or the one named in `to`, and releases your lease. `hold: true` keeps it. Returns the tickets this unblocked. |
| `complete` | Marks a ticket done and returns the tickets that just became unblocked. |

## Reading

| Tool | What it does |
|---|---|
| `get_ticket` | Reads one ticket. The default is a short summary; `all` returns everything, comments included. |
| `query_tickets` | Filters tickets by status, category, labels, assignee, parent, readiness, blocked state or text. Clauses are ANDed. |
| `get_plan` | The dependency plan under a ticket: open work grouped into parallel waves, plus the critical path. |
| `ticket_history` | Everything that happened to a ticket, oldest first. |
| `wait_for_changes` | Blocks until events happen after a cursor, or up to 60 seconds. Call it without `since` to get the current cursor. |
| `describe_workspace` | Projects, statuses with their categories, known labels with counts, and settings. |
| `workspace_stats` | Counts by status and category, plus ready, blocked and leased totals. |
| `list_labels` | Labels with counts. Patterns are a name, `key:*` or `prefix*`. |

## Writing

| Tool | What it does |
|---|---|
| `create_ticket` | Creates one ticket. |
| `batch` | Applies many operations atomically, with temporary ids, so one call can create an epic, its children and their `depends_on` edges. Its `comment` op takes the same optional `outcome` as `add_comment`, so one batch can post a stage's result and `advance` the ticket. |
| `update_ticket` | Patches a ticket. Pass `if_version` to guard against concurrent edits. |
| `delete_ticket` | Permanently deletes a ticket (admin). Prefer setting it to cancelled. |
| `add_comment` | Appends a comment. An optional `outcome`, `passed` or `failed`, marks it as your stage's result, a report to whoever drives the ticket. |
| `delete_comment` | Deletes one of your own comments, or any as admin. |

## Attachments

| Tool | What it does |
|---|---|
| `attach_file` | Attaches a file (up to 100 MiB). Returns a single-use URL, valid for 10 minutes, that you `PUT` the bytes to. On a local board it returns the `qt` command to run instead. |
| `get_attachment` | Returns a URL to download one attachment. |
| `remove_attachment` | Removes an attachment. |

## Skills

The server also serves its [agent skills](/docs/skills/) through the MCP
skills extension, so a client that supports it loads them from the same
connection.
