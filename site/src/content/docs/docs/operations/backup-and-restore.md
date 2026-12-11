---
title: "Backup and restore"
description: "Take consistent snapshots of a running server, check them, and put one back."
sidebar:
  order: 1
---

A cutie server keeps everything in its data directory:

| Path | Holds |
|---|---|
| `system.db` | Workspaces, tokens, people, invites and sessions |
| `tenants/<workspace id>.db` | One workspace: its events and tickets |
| `tenants/<workspace id>.db.hooks` | Webhook delivery positions (only for workspaces with webhooks) |
| `blobs/` | Attachment bytes, unless you use [S3](/docs/deploy/s3/) |

Back all of it up. The two kinds of database are SQLite files, so copying one
while the server writes to it can give you a torn copy. Use the snapshots below
instead.

For a portable copy of the tickets themselves, in JSON lines or CSV, see
[Export](/docs/reference/export/).

## Snapshots

Start the server with a backup directory and it writes a consistent snapshot
(SQLite `VACUUM INTO`, which doesn't block writers) of every workspace that
changed, plus one of `system.db`:

```sh
qt serve --backup-dir /data/backups      # or CUTIE_BACKUP_DIR
```

It snapshots every 15 minutes and keeps the newest 8 of each (`--backup-every`,
`--backup-keep`). Files are named `<workspace id>-<UTC timestamp>.db` and
`system-<UTC timestamp>.db`. Find a workspace's id with `qt admin workspace ls`.

Snapshots land on the same disk as the data, so also ship them elsewhere, with
`rclone`, `aws s3 sync` or your host's own backup:

```sh
aws s3 sync /data/backups s3://my-bucket/cutie-backups
```

For one snapshot on demand, from the server's host, with the server running:

```sh
qt admin backup acme ./acme-before-upgrade.db
```

Snapshots hold tickets and events only. Attachment bytes live in `blobs/` (or
your bucket) and need their own backup. A snapshot restored after an
attachment was removed brings the attachment's row back without its file; its
download is a 404, so remove it and attach the file again.

## Check a snapshot

`qt admin verify` replays a workspace's event log and checks that it produces
exactly the stored tickets. It reads the file and is safe to run against a live
server's data directory, and against a copy:

```sh
qt admin verify acme
# ok: 2 tickets, 0 comments, 0 attachments, 3 members, seq 6 — projections match event replay
```

To check a snapshot file without touching the server's data, point verify at
it:

```sh
qt admin verify --db /data/backups/ws_yqp2egyhdfsj-20261209T001429Z.db
```

## Restore a workspace

1. Stop the server, so nothing is writing.
2. Replace the workspace's database with the snapshot, and remove its
   write-ahead files so SQLite doesn't replay the old ones over it:

   ```sh
   cd /data/tenants
   cp /data/backups/ws_yqp2egyhdfsj-20261209T001429Z.db ws_yqp2egyhdfsj.db
   rm -f ws_yqp2egyhdfsj.db-wal ws_yqp2egyhdfsj.db-shm
   ```

   Leave the `.hooks` file where it is. It lets cutie notice that the log went
   backwards, and mark each webhook as failing with `cursor_reset` rather than
   quietly re-sending events a receiver has already seen. Re-enable the hook
   once its receiver is ready for the repeat.
3. Check it, then start the server:

   ```sh
   qt admin verify acme
   ```

Anything written after the snapshot is gone. Clients watching the board get a
`cursor_reset` and reload from a fresh snapshot, which is the intended
behaviour.

**Restoring `system.db`** brings back its tokens and people as they were then:
a token revoked since is valid again, and one minted since is gone. Restore it
only when it is the file you lost, and revoke what shouldn't be back.

**Restoring a whole data directory** from a volume or filesystem snapshot works
too, but it also brings back the old `.hooks` files, so a webhook receiver can
miss events with no warning. Delete the `.hooks` files after such a restore if
you can't tell whether receivers saw those events.
