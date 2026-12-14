---
title: "Outbound webhooks"
description: "Send the change stream to your own receiver, signed and resumable."
sidebar:
  order: 6
---

A workspace admin can register a URL that receives the board's events as
they commit, for systems that can't hold a watch stream open (CI bots,
Slack bridges, deploy tools). A hook publishes the event stream over
another transport: it carries facts, never rules. Any "when X happens, do
Y" logic lives in the receiver.

## Register a hook

```sh
curl -s -X POST "$CUTIE_URL/v1/hooks" -H "Authorization: Bearer $CUTIE_TOKEN" \
  -d '{"url":"https://ci.example.com/qt","filter":{"types":["ticket","lease"],"project":"T"}}'
```

```json
{
  "id": "h_bfda932ee9548446",
  "dest": "https://ci.example.com",
  "filter": {"types": ["lease", "ticket"], "project": "T"},
  "state": "enabled",
  "cursor": 2,
  "created_by": "root",
  "created_at": "2026-12-08T22:05:15.408015471Z",
  "url": "https://ci.example.com/qt",
  "secret": "cutiewh_example_not_a_real_secret"
}
```

The secret is shown once, so store it. A new hook starts at the head of the
log (`cursor` is the last event already written), so it receives only events
from now on.

## What a delivery looks like

Each delivery is one `POST` with a JSON body, `{"events": [...], "cursor": N}`.
The events are the same objects `/v1/changes` returns, in commit order, and
only the ones that match the filter. `cursor` is the last seq the batch read,
matched or not. These are real deliveries, from creating a ticket with a
label, claiming it, commenting, and completing it:

```http
POST /qt HTTP/1.1
Content-Type: application/json
User-Agent: qt/13635a8
X-Cutie-Hook: h_bfda932ee9548446
X-Cutie-Timestamp: 1796767525
X-Cutie-Signature: sha256=958fe3f8c5606c5772d1df9e5a12a1f1536d5a3959e3de9972c4ad2d0a1d8420
```

A ticket is created (`ticket.created` carries the full set of fields):

```json
{"events":[{"seq":4,"ts":"2026-12-08T22:05:25.70711356Z","actor":"root","type":"ticket.created","id":"T-1","data":{"labels":["area:auth"],"priority":2,"status":"todo","status_id":2,"title":"Token store","version":1}}],"cursor":4}
```

A ticket that depends on it:

```json
{"events":[{"seq":5,"ts":"2026-12-08T22:05:25.714516209Z","actor":"root","type":"ticket.created","id":"T-2","data":{"depends_on":["T-1"],"priority":2,"status":"todo","status_id":2,"title":"Session API","version":1}}],"cursor":5}
```

An agent claims T-1 (`lease.acquired` carries the holder and expiry, and a
lease event doesn't bump the ticket's `version`):

```json
{"events":[{"seq":6,"ts":"2026-12-08T22:05:25.726794186Z","actor":"root","type":"lease.acquired","id":"T-1","data":{"expires_at":"2026-12-08T22:10:25.726794186Z","holder":"root","status":"todo","status_id":2}}],"cursor":6}
```

A comment:

```json
{"events":[{"seq":7,"ts":"2026-12-08T22:05:25.738885628Z","actor":"root","type":"comment.added","id":"T-1","data":{"body":"found it","comment":1}}],"cursor":7}
```

The ticket is completed. One commit can carry several events, so a batch can
hold more than one (`ticket.updated` has only the changed fields plus
`version`, and a status change releases the lease):

```json
{"events":[{"seq":8,"ts":"2026-12-08T22:05:25.753338555Z","actor":"root","type":"ticket.updated","id":"T-1","data":{"status":"done","status_id":5,"version":2}},{"seq":9,"ts":"2026-12-08T22:05:25.753338555Z","actor":"root","type":"lease.released","id":"T-1","data":{"holder":"root","reason":"status_changed"}}],"cursor":9}
```

Later, a comment posted with an agent's token also carries `agent`, the token's
name, and a stage's result carries `outcome`. The server sets `agent` from
the token the request authenticated with. A request can't set it.

```json
{"events":[{"seq":10,"ts":"2026-12-08T22:06:02.11843262Z","actor":"anna","type":"comment.added","id":"T-1","data":{"agent":"fizz","body":"Implemented; tests pass.","comment":2,"outcome":"passed"}}],"cursor":10}
```

Reply with any 2xx to acknowledge. One request is in flight per hook.

## Filters

The `filter` is the watch filter. Leave it out and the hook gets every event,
including the `hook.*` events that record hook configuration.

| Field | Matches |
|---|---|
| `types` | Event types by prefix: `ticket` matches `ticket.created` and `ticket.updated`, `lease` matches every lease event, `comment.added` matches exactly that one. `comment.outcome` matches the `comment.added` events that carry an `outcome` (a stage's result). |
| `ids` | Only events on these tickets. |
| `project` | Only events on this project's tickets (its prefix). |
| `exclude_actors` | Drop events caused by these principals, such as a bot that would otherwise hear itself. It never drops an event matched by `comment.outcome`. That is on purpose: an outcome is a report to whoever drives the ticket, even when that driver shares the poster's token. |

The fields combine, so an event has to pass all of them. Some examples:

```json
{"types": ["ticket.updated"], "project": "AUTH"}
```

Every ticket change in the `AUTH` project, such as a status change or a new
assignee, and nothing else.

```json
{"types": ["comment.added"], "ids": ["AUTH-12"], "exclude_actors": ["gitlab-ci"]}
```

New comments on `AUTH-12`, ignoring the ones your CI bot writes.

```json
{"types": ["lease"]}
```

Every claim, heartbeat and release across the workspace.

## Delivery, signatures and failures

- **Delivery is at least once.** The cursor advances after a 2xx and is
  saved about once a second, so a crash re-sends at most the last second of
  batches. Dedupe on `seq`.
- **Signature:** `X-Cutie-Signature: sha256=<hex HMAC-SHA256(secret,
  X-Cutie-Timestamp + "." + body)>`. `X-Cutie-Timestamp` is unix seconds; reject
  old ones to stop replays. `X-Cutie-Hook` names the hook.

  ```python
  expected = "sha256=" + hmac.new(secret.encode(), ts.encode() + b"." + body, hashlib.sha256).hexdigest()
  ok = hmac.compare_digest(expected, request.headers["X-Cutie-Signature"])
  ```
- **Failures** (non-2xx, timeout after 10 s, a redirect) retry with backoff
  from the same cursor. After 15 minutes of failure the hook goes `failing`
  and pauses. `GET /v1/hooks` shows its `lag` and `last_error`.
  `PATCH /v1/hooks/{id} {"enabled":true}` resumes and delivers the backlog;
  `POST /v1/hooks/{id}/reset` skips to the head and reports the skipped
  range.
- **Hook URLs are refused** if they resolve to loopback, private,
  link-local or CGNAT addresses, checked again on every connection. Start
  the server with `--hooks-allow-private` (`CUTIE_HOOKS_ALLOW_PRIVATE=1`) to
  reach a receiver on your LAN, such as a self-hosted GitLab. Local boards
  (`qt init`) deliver too, from their daemon, and allow localhost.
- **The URL and secret are never in the event log.** The log records who
  created, changed, rotated or deleted a hook, and the destination's
  origin. `GET /v1/hooks` never shows them either; rotate the secret with
  `POST /v1/hooks/{id}/secret`.
- **Restores:** restore a workspace by replacing its `.db` with a `qt admin
  backup` copy, and keep the current `<id>.db.hooks` file beside it. That
  sidecar records what each hook last delivered. After a restore the log
  reuses seqs the receiver has already seen, so the hook goes `failing`
  with `cursor_reset` instead of sending them. Then either reset it, or
  re-enable it once the receiver has forgotten seqs above the hook's
  cursor.
  - A restore that copies the whole data directory, such as a filesystem
    or volume snapshot, also restores the old `.hooks` file, so the rewind
    goes undetected.
