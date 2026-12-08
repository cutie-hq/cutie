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

```sh
curl -s -X POST "$CUTIE_URL/v1/hooks" -H "Authorization: Bearer $CUTIE_TOKEN" \
  -d '{"url":"https://ci.example.com/qt","filter":{"types":["ticket"],"project":"T"}}'
# → {"id":"h_…","dest":"https://ci.example.com","state":"enabled","cursor":42,…,"secret":"cutiewh_…"}
```

- **Body:** `{"events":[…],"cursor":N}`, with events as `/v1/changes`
  returns them, in commit order, matching events only, and one request in
  flight per hook. `cursor` is the last seq read, matched or not.
- **Filter:** the watch filter. `types` takes prefixes (`ticket`, `lease`,
  `comment.added`); `ids`, `project` and `exclude_actors` work as on
  `/v1/watch`. With no filter the hook gets every event, including the
  `hook.*` events that record hook configuration.
- **Delivery is at least once.** The cursor advances after a 2xx and is
  saved about once a second, so a crash re-sends at most the last second of
  batches. Dedupe on `seq`.
- **Signature:** `X-Cutie-Signature: sha256=<hex HMAC-SHA256(secret,
  X-Cutie-Timestamp + "." + body)>`. `X-Cutie-Timestamp` is unix seconds; reject
  old ones to stop replays. `X-Cutie-Hook` names the hook.

  ```python
  expected = "sha256=" + hmac.new(secret, ts.encode() + b"." + body, hashlib.sha256).hexdigest()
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
