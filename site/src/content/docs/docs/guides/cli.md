---
title: "Sign in and work tickets with qt"
description: "Log the CLI in, create projects and tickets, claim, hand off and complete work, and attach files."
sidebar:
  order: 2
---

Log in once and the CLI remembers it:

```sh
qt auth login            # prompts for the URL, then signs in through the browser: approve the code it shows
qt auth login --url https://cutie.example.com --project AUTH --no-browser   # print the link instead of opening it
qt auth login --url https://cutie.example.com --token-stdin --project AUTH < token-file   # a token instead (CI, servers without OIDC)
qt auth login --url https://cutie.example.com --project ''   # signing in again keeps the default project; '' clears it
qt auth status           # URL, principal, workspace, scope, project, token masked (cutie_abcd…wxyz)
qt config set project AUTH   # this repo's default project
qt auth logout           # forgets the login (doesn't revoke the token)
```

The login is saved in `~/.config/cutie/config.json` (mode 0600), and
`CUTIE_URL` and `CUTIE_TOKEN` override it. A project you map to is saved there
too, not in the repo, and every clone and worktree of the same origin shares
it.

On a server with [OIDC sign-in](/docs/guides/oidc/),
`qt auth login` prints a link and a code (and opens the link on a desktop);
you approve it in the web UI, signed in through the identity provider, and
the CLI saves a token of its own: named for the machine (`anna@laptop qt-cli`), acting as you, write
access unless you pick otherwise (admins can choose admin). It shows up in
Settings → Agent tokens, where revoking it signs the CLI out; it also stops
working after 90 days unused, and signing in again from the same machine
replaces it. A server without OIDC has no browser sign-in: in a terminal,
`qt auth login` asks for a token instead (`--device` refuses to); without
one, pass `--token-stdin`.

A ticket belongs to a project, which owns its id prefix (AUTH in AUTH-12)
and numbers its tickets. A new workspace has none and there is no default
prefix, so an admin creates the first project (or several), here or in the
web UI's Settings:

```sh
qt project add AUTH "Auth service"    # admin; qt project ls lists them
qt new "Token store" -l area:auth     # AUTH-1 (with several projects: --project AUTH)
qt new "Session API" -l area:auth -d AUTH-1
qt claim                 # leases AUTH-1; it stays in todo (the lease shows it's taken)
qt claim AUTH-2          # hand-pick: leases every id named, or none and says why ("blocked by AUTH-1"; still exits 0)
qt done AUTH-1           # → "AUTH-1 → done (v2)" then "unblocked: AUTH-2"
qt claim AUTH-2          # ...work it, then:
qt advance AUTH-2 --to in_review   # hand off to a named stage (default: the next one)
qt advance AUTH-2 --to in_progress --hold   # move it and keep your lease (you must hold it)
qt done --merged         # post-merge CI: every ticket HEAD's merge brings in; --merged=A..B for a push (see Complete tickets on merge)
qt comment AUTH-2 "found it"   # short for qt comment add; qt comment rm AUTH-2 N deletes one (yours, or any as admin)
qt comment AUTH-2 --outcome passed "built: 3 commits, make test ok"   # your stage's result (passed or failed), a report to whoever drives the ticket
qt comment AUTH-2 --body-file - < report.md   # the text from a file (- for stdin), for long Markdown; a bare - as the text is refused
qt edit AUTH-2 --add-link mr=https://git.example.com/g/r/-/merge_requests/7   # a link is a ticket (relates=AUTH-1) or a URL; mr = its merge request
qt rm AUTH-9             # admin: permanently delete a ticket (prompts; prefer cancelling)
qt plan AUTH-1 ; qt ls --ready ; qt watch
qt claim --project OPS ; qt ls --project OPS ; qt watch --project OPS   # one project's tickets
qt watch --ids AUTH-2 --types comment.added --exclude-actor me --once --timeout 14m
                         # wait for someone else's comment; prints "(next: --since N)" to resume
qt watch --ids AUTH-2 --hold --types comment.added --once
                         # the same, renewing your lease on AUTH-2 meanwhile (never claims); exit 3 if it's lost
qt watch --ids AUTH-2 --types comment.added,comment.outcome --exclude-actor me --once
                         # the same, plus outcome comments from anyone, yours included: --exclude-actor never drops them
qt watch --until AUTH-2 --timeout 1h   # exit 0 once AUTH-2 is done or cancelled (AUTH-2:in_review for a status)
qt watch --label area:auth             # only tickets with the label (key:* and prefix* too)
```

`qt --help` lists the commands in five groups: ticket work (the commands
above, kept short for agents), ticket parts, workspace, setup and server.
Outside ticket work a command is a noun, then a verb: `qt attachment ls`,
`qt label ls`, `qt workspace show`, `qt admin token add`.

Every command prints terse text (a ticket as a header line plus what is
set, a write as one line saying what happened); `--json` prints the
server's JSON response instead. The output is the same whether or not
stdout is a terminal.

A ticket's body holds up to 512 KiB (UTF-8) and a comment up to 64 KiB;
a larger write is refused as `invalid` (link to large logs or files
instead). Bodies written under the earlier 1 MiB limit still load.

Files attach to tickets (up to 100 MiB each), stored in the blob store (see
[Docker](/docs/deploy/docker/)):

```sh
qt attachment add AUTH-2 crash.log    # → "attached crash.log to AUTH-2 (attachment 1)"; --name, --type; - reads stdin (with --name)
qt attachment ls AUTH-2               # lists them: #1 crash.log (5.2 KiB, text/x-log) agent-1 ... (qt get -f +attachments too)
qt attachment get AUTH-2 1 | tail     # download to stdout, or -o FILE
qt attachment rm AUTH-2 1             # remove it and delete its file (write; prompts, -y skips)
curl -T shot.png -H "Authorization: Bearer $CUTIE_TOKEN" "$CUTIE_URL/v1/tickets/AUTH-2/attachments?name=shot.png"
```

Over MCP, `attach_file` returns a signed URL that `curl -T <file> <url>`
uploads to without a token (single-use, 10 minutes), and `get_attachment`
one to download from. On a local board they return the `qt` command to run
instead. Every upload stores its own copy of the bytes (no dedupe), and
removing an attachment, or deleting its ticket, deletes them. Backups
(`--backup-dir`) carry attachment metadata only, so
restoring a backup taken before a removal brings the attachment back
without its bytes (its download is a 404). To invalidate every outstanding signed URL,
delete the signing key (`DELETE FROM keys` in `system.db`); a new one is
made on next use.

With one project a bare number (`qt get 12`) is enough; with several, ids
need their prefix. Dependencies, parents and links may cross projects, and
`claim_next` waits on them like any other. Data from before projects is not
migrated: wipe such a workspace rather than upgrade it.
