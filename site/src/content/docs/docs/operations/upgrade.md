---
title: "Upgrade and roll back"
description: "Move a server to a newer qt, and what to do if it goes wrong."
sidebar:
  order: 3
---

## Upgrade

1. Take a snapshot first: `qt admin backup acme ./acme-before-upgrade.db` for
   each workspace, plus a copy of `system.db`. See
   [Backup and restore](/docs/operations/backup-and-restore/).
2. Replace the binary or the image and restart.

`qt serve` migrates each database to the new schema as it opens it, and the
server reports its version in the `server listening` line at startup. Nothing
else is needed for a new release.

How the swap goes depends on how you run it:

- **Docker and Compose:** pull the new image and recreate the container.
- **Kubernetes:** a `Recreate` rollout stops the old pod before the new one
  starts, which is the simplest. See [Kubernetes](/docs/deploy/kubernetes/) for
  the rolling variant, which hands the data directory from the old pod to the
  new one.
- **A binary on a host:** stop the old `qt serve`, replace the binary, start it
  again.

Two servers never write to one data directory at once. A server started on a
directory another still holds waits for it to let go, and holds the requests it
receives until then, so clients see a short delay rather than an error.

Download a new `qt` for your machine from your own server, at
`/v1/cli?os=linux&arch=amd64`, or from the release page.

## Roll back

A newer `qt` migrates databases forward, and an older one refuses to open a
database a newer one has migrated. You can't roll back by starting the old
binary against the same data. Roll back by restoring the snapshots you took
before the upgrade
([Restore a workspace](/docs/operations/backup-and-restore/#restore-a-workspace)),
then start the old version. Writes since the snapshot are lost, so a failed
upgrade is best caught early.
