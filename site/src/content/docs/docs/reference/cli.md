---
title: CLI reference
description: Every qt command and flag, generated from qt --help.
sidebar:
  order: 1
---

Generated from the binary's own help, so it matches the version it was built
from. Run `qt <command> --help` for the same text.

## Global flags

```text
      --as string   local board: act as this name (lease holder, comment author; env CUTIE_AS, default $USER)
      --global      use the global login (qt auth login) even where a local board is found
      --json        print the server's JSON instead of text
```

## qt advance

```text
Hand off to the next status, or --to a named one (releases your lease; --hold keeps it)

Usage:
  qt advance [id] [flags]

Examples:
  qt advance T-12                      # to the next status
  qt advance T-12 --to in_review
  qt advance T-12 --to in_review --hold   # keep your lease there

Flags:
  -h, --help                  help for advance
      --hold                  keep your lease in the new status (you must hold it)
      --merged rev[="HEAD"]   take the tickets from the commit at rev (default HEAD), or from each merge in a range from..to, for a post-merge CI job; no ticket there is a note, exit 0
      --to string             target status (default: the next one)
```

## qt batch

```text
Apply an atomic batch ({"ops":[...]} or a bare array)

Usage:
  qt batch -f <file|-> [flags]

Examples:
  qt batch -f plan.json
  echo '[{"op":"create","ref":"$a","title":"Token store"},{"op":"create","title":"Session API","depends_on":["$a"]}]' | qt batch -f -

Flags:
  -f, --file string   batch JSON file (- for stdin) (default "-")
  -h, --help          help for batch
```

## qt claim

```text
Lease the given tickets (all or none), else the branch's ticket, else (or
with --next) the next claimable one, and print each leased ticket.

Claiming ids that can't all be leased leases none and prints why for each
("not claimed (nothing leased):"); it still exits 0.

Usage:
  qt claim [id...] [flags]

Examples:
  qt claim --next                      # the most urgent ready ticket
  qt claim --next -l area:api --ttl 30m
  qt claim T-12 T-13                   # both, or neither
  qt claim                             # the ticket this branch is named after

Flags:
      --all-projects      claim from every project, not just the default one
      --assignee string   comma list of me, - (unassigned) and names; any matches, e.g. me,-
  -h, --help              help for claim
  -l, --label strings     required labels (key:* allowed)
      --next              claim the next claimable ticket even on a branch named after one
      --parent string     only children of this ticket
      --project string    only this project's tickets (its prefix; default: the repo's or login's project)
      --status string     stage queue (default: ready status)
      --ttl string        lease length, e.g. 10m (heartbeats renew by it)
```

## qt done

```text
Complete a ticket; prints what it unblocked

Usage:
  qt done [id] [flags]

Examples:
  qt done T-12
  qt done                              # the ticket this branch is named after
  qt done --merged                     # in a post-merge CI job: the tickets in the merge commit

Flags:
  -h, --help                  help for done
      --merged rev[="HEAD"]   take the tickets from the commit at rev (default HEAD), or from each merge in a range from..to, for a post-merge CI job; no ticket there is a note, exit 0
```

## qt edit

```text
Patch a ticket

Usage:
  qt edit <id> [flags]

Examples:
  qt edit T-12 --status in_review --add-label qa:required
  qt edit T-12 --title "Fix the login redirect loop" -p 0
  qt edit T-12 --add-dep T-9 --rm-dep T-3
  qt edit T-12 --add-link mr=https://github.com/acme/app/pull/41
  qt edit T-12 --if-version 4 --assignee ""   # only if nobody changed it since you read it

Flags:
      --add-dep strings        
      --add-label strings      
      --add-link stringArray   TYPE=TICKET or TYPE=URL, e.g. mr=https://… (repeatable)
      --assignee string        me or a member's principal; empty to unassign
  -b, --body string            replace body
      --body-file string       replace body from file (- for stdin)
  -h, --help                   help for edit
      --if-version uint        fail unless the ticket is at this version
      --parent string          empty to clear
  -p, --priority int            (default 2)
      --rm-dep strings         
      --rm-label strings       
      --rm-link stringArray    TYPE=TICKET or TYPE=URL (repeatable)
      --status string          
      --title string
```

## qt export

```text
Export tickets as JSON lines (lossless) or CSV, to stdout or -o

Usage:
  qt export [flags]

Examples:
  qt export -o board.jsonl             # the whole workspace, every field
  qt export --project AUTH -s todo,in_progress --format csv -o open.csv

Flags:
      --format string    jsonl (every field, comments, attachment metadata) or csv (one row per ticket, for spreadsheets) (default "jsonl")
  -h, --help             help for export
  -o, --output string    write to this file instead of stdout
      --project string   only this project's tickets (its prefix); default: every project
  -s, --status strings   only these statuses
```

## qt get

```text
Show a ticket (default: the one the branch is named after)

Usage:
  qt get [id] [flags]

Examples:
  qt get T-12
  qt get T-12 -f +body,+comments
  qt get                               # the ticket this branch is named after

Flags:
  -f, --fields string   fields: all (comments included), default, +body, +comments, ... (default "all")
  -h, --help            help for get
```

## qt heartbeat

```text
Extend your lease by its own length (the ttl it was claimed with)

Usage:
  qt heartbeat [id] [flags]

Examples:
  qt heartbeat T-12

Flags:
  -h, --help   help for heartbeat
```

## qt history

```text
Show everything that happened to a ticket

Usage:
  qt history <id> [flags]

Examples:
  qt history T-12

Flags:
  -h, --help           help for history
      --limit int      max events (default 200)
      --since string   only events after this cursor
```

## qt import

```text
Import one project's tickets, keeping their numbers (cutie's JSON lines: qt export's, or your own)

Usage:
  qt import [file|-] --project <PREFIX> [flags]

Examples:
  qt export --project T -o board.jsonl && qt --global import board.jsonl --project T --dry-run
  qt import board.jsonl --project T --map-user anna=anna.k --map-status triage=backlog

Flags:
      --dry-run              check and print the counts and mappings; write nothing
      --format string        the source format: jsonl (cutie's JSON lines; see the Import guide) (default "jsonl")
  -h, --help                 help for import
      --map-status strings   source=destination status, repeated or comma separated (default: the same name, else the only status of its category)
      --map-user strings     source=member to assign, or source=- to leave unassigned (default: the same name, if a member)
      --project string       the destination project's prefix (required); ticket numbers are kept under it
```

## qt ls

```text
List tickets

Usage:
  qt ls [flags]

Examples:
  qt ls --ready                        # what can be claimed now
  qt ls -s in_review -l area:api       # one status, one label
  qt ls -q "login redirect"            # full-text search
  qt ls --assignee me,- --order priority
  qt ls --blocked

Flags:
      --all-projects       every project, not just the default one
      --assignee string    comma list of me, - (unassigned) and names; any matches, e.g. me,-
      --blocked            only tickets with open dependencies
      --category strings   todo, active, done, cancelled
      --cursor string      page cursor
      --fields string      fields to return, never comments; prints each ticket as qt get does
  -h, --help               help for ls
  -l, --label strings      labels (all must match; key:* allowed)
      --limit int          max results (default 50)
      --order string       relevance (default with -q), n (default otherwise), -n or priority
      --parent string      children of this ticket
      --project string     only this project's tickets (its prefix; default: the repo's or login's project)
  -q, --query string       full-text search over title, body and comments: words stemmed, word* for prefix, no other operators
      --ready              only claimable tickets
      --reporter string    who created the ticket: name or me
  -s, --status strings     status names
```

## qt new

```text
Create a ticket

Usage:
  qt new <title> [flags]

Examples:
  qt new "Fix the login redirect" -p 1 -l kind:bug -l area:web
  qt new "Add CSV export" --parent T-12 --dep T-14 -b "Done when: /export returns a CSV"
  qt new "Write the spec" --body-file spec.md --assignee me

Flags:
      --assignee string    owner: me or a member's principal
  -b, --body string        body (markdown)
      --body-file string   read body from file (- for stdin)
  -d, --dep strings        depends on
  -h, --help               help for new
  -l, --label strings      labels
      --link stringArray   TYPE=TICKET or TYPE=URL, e.g. relates=T-12 or mr=https://… (repeatable)
      --parent string      parent ticket
  -p, --priority int       0 (urgent) – 3 (default 2)
      --project string     project prefix (default: the repo's or login's project; required when there are several and no default)
      --status string      initial status
```

## qt plan

```text
Show parallel waves and the critical path

Usage:
  qt plan <id> [flags]

Examples:
  qt plan T-1                          # waves of work that can run in parallel

Flags:
  -h, --help   help for plan
```

## qt release

```text
Give up your lease

Usage:
  qt release [id] [flags]

Examples:
  qt release T-12

Flags:
  -h, --help   help for release
```

## qt rm

```text
Permanently delete a ticket (admin); cannot be undone

Usage:
  qt rm <id> [flags]

Examples:
  qt rm T-12                           # admin; cannot be undone

Flags:
  -h, --help   help for rm
  -y, --yes    skip the confirmation prompt
```

## qt watch

```text
Stream changes (SSE); reconnects on drop

Usage:
  qt watch [flags]

Examples:
  qt watch                             # everything, until interrupted
  qt watch --ids T-12 --until T-12:done --timeout 14m
  qt watch -l area:api --types ticket,comment.added
  qt watch --once --timeout 14m        # one event, then the cursor to resume from
  qt watch --ids T-12 --types comment.outcome --once   # wait for a stage's outcome comment

Flags:
      --all-projects            every project, not just the default one
      --exclude-actor strings   drop events by this principal (repeatable; me = you)
  -h, --help                    help for watch
      --hold                    keep renewing the leases you hold on --ids while watching (never claims); exit 3 if one is lost
      --ids strings             only these tickets
  -l, --label strings           only tickets with these labels (all must match; key:* and prefix* allowed)
      --once                    exit after the first matching event, printing the cursor to resume from
      --project string          only this project's tickets (its prefix; default: the repo's or login's project, unless --ids)
      --since string            resume after this cursor
      --timeout duration        exit after this long (e.g. 14m), printing the cursor to resume from
      --types strings           event types or prefixes (ticket, lease, comment.added...); comment.outcome: outcome comments, from anyone (--exclude-actor never drops them)
      --until string            exit 0 when a ticket reaches a status: ID[:STATUS] (default: done or cancelled); with --timeout, exit 1 if it doesn't
```

## qt attachment

```text
Attach files to tickets, list, download and remove them

Usage:
  qt attachment [flags]
  qt attachment [command]

Available Commands:
  add         Attach a file to a ticket (default ticket: the one the branch is named after; - reads stdin, with --name)
  get         Download an attachment to stdout, or to a file with -o (ids: qt attachment ls)
  ls          List a ticket's attachments (default ticket: the one the branch is named after)
  rm          Remove an attachment and delete its file (write); cannot be undone

Flags:
  -h, --help   help for attachment
Use "qt attachment [command] --help" for more information about a command.
```

### qt attachment add

```text
Attach a file to a ticket (default ticket: the one the branch is named after; - reads stdin, with --name)

Usage:
  qt attachment add [id] <file> [flags]

Examples:
  qt attachment add T-12 screenshot.png
  qt attachment add T-12 - --name test.log < test.log

Flags:
  -h, --help          help for add
      --name string   file name to store (default: the file's base name)
      --type string   content type (default: guessed from the name)
```

### qt attachment get

```text
Download an attachment to stdout, or to a file with -o (ids: qt attachment ls)

Usage:
  qt attachment get [id] <attachment> [flags]

Flags:
  -h, --help            help for get
  -o, --output string   write to this file instead of stdout
```

### qt attachment ls

```text
List a ticket's attachments (default ticket: the one the branch is named after)

Usage:
  qt attachment ls [id] [flags]

Flags:
  -h, --help   help for ls
```

### qt attachment rm

```text
Remove an attachment and delete its file (write); cannot be undone

Usage:
  qt attachment rm [id] <attachment> [flags]

Flags:
  -h, --help   help for rm
  -y, --yes    skip the confirmation prompt
```

## qt comment

```text
Comment on a ticket: qt comment [id] <text> is short for qt comment add
[id] <text>. The ticket defaults to the one the branch is named after.

--body-file <file> reads the text from a file instead (- for stdin), which
spares long Markdown the shell's quoting. A text of exactly "-" is refused:
it is not stdin.

Only the first argument is matched against add and rm, so on the ticket's
branch a comment that is exactly "add" or "rm" needs --: qt comment -- add

Usage:
  qt comment [id] (<text> | --body-file <file>) [flags]
  qt comment [command]

Available Commands:
  add         Add a comment (default ticket: the one the branch is named after)
  rm          Permanently delete a comment (yours, or any as admin); cannot be undone (ids: qt get -f +comments)

Flags:
      --body-file string   read the comment from a file (- for stdin) instead of the text argument
  -h, --help               help for comment
      --outcome string     passed or failed: this comment is your stage's result, a report to whoever drives the ticket
Use "qt comment [command] --help" for more information about a command.
```

### qt comment add

```text
Add a comment (default ticket: the one the branch is named after)

Usage:
  qt comment add [id] (<text> | --body-file <file>) [flags]

Examples:
  qt comment T-12 "Root cause is the stale cookie; fixing it in the session store"
  qt comment "Plan approved"           # on the ticket this branch is named after
  qt comment T-12 --outcome passed "Implemented in 3 commits; make test 812 ok"   # a stage's result
  qt comment T-12 --body-file - < plan.md   # long Markdown from a file (- for stdin)

Flags:
      --body-file string   read the comment from a file (- for stdin) instead of the text argument
  -h, --help               help for add
      --outcome string     passed or failed: this comment is your stage's result, a report to whoever drives the ticket
```

### qt comment rm

```text
Permanently delete a comment (yours, or any as admin); cannot be undone (ids: qt get -f +comments)

Usage:
  qt comment rm [id] <comment> [flags]

Flags:
  -h, --help   help for rm
  -y, --yes    skip the confirmation prompt
```

## qt audit

```text
Reads the workspace's audit log: tokens minted, rotated and revoked; members invited and removed; sign-ins; device and MCP client approvals; CI policies added and removed. Each line names the actor and the credential they used (token:<id>, session:<id>, qt admin, ci:<policy>, oidc, oauth:<client>). Ticket changes are in qt history and qt watch.

Usage:
  qt audit [flags]

Examples:
  qt audit --since 24h
  qt audit --action token.minted,token.revoked --actor anna

Flags:
      --action strings   only these actions, e.g. token.minted,token.revoked
      --actor string     only this principal's actions
      --cursor uint      entries older than this (the cursor a previous page printed)
  -h, --help             help for audit
      --limit int        max entries (1-500) (default 50)
      --since string     only entries since this RFC 3339 time, or this long ago (24h)
```

## qt ci

```text
CI without stored secrets: trust policies for CI jobs' OIDC tokens

Usage:
  qt ci [flags]
  qt ci [command]

Available Commands:
  policy      List, add and remove CI trust policies (admin)
  setup       Wire post-merge ticket completion into this repo's CI: trust policy, CI config, and the variable to set

Flags:
  -h, --help   help for ci
Use "qt ci [command] --help" for more information about a command.
```

### qt ci policy

```text
List, add and remove CI trust policies (admin)

Usage:
  qt ci policy [flags]
  qt ci policy [command]

Available Commands:
  add         Trust a CI provider's job tokens (admin): matching jobs act as --principal with no stored secret
  ls          List CI trust policies (admin)
  rm          Remove a CI trust policy (admin); revokes the tokens exchanged under it

Flags:
  -h, --help   help for policy
Use "qt ci policy [command] --help" for more information about a command.
```

#### qt ci policy add

```text
Trust a CI provider's job tokens (admin): matching jobs act as --principal with no stored secret

Usage:
  qt ci policy add [flags]

Examples:
  qt ci policy add --issuer https://gitlab.com --audience https://cutie.example.com \
    --subject 'project_path:group/repo:ref_type:branch:ref:main' --principal gitlab-ci
  qt ci policy add --issuer https://token.actions.githubusercontent.com --audience https://cutie.example.com \
    --subject 'repo:owner/repo:ref:refs/heads/main' --principal github-ci

Flags:
      --audience string     the aud the job's token carries: this server's URL (default: CUTIE_URL's origin, else the login's)
      --claim stringArray   another claim the token must match, name=glob (repeatable), e.g. ref_protected=true
  -h, --help                help for add
      --issuer string       the CI provider's OIDC issuer, e.g. https://gitlab.com or https://token.actions.githubusercontent.com
      --principal string    who the job acts as, e.g. gitlab-ci (joins as a member)
      --scope string        read or write (default "write")
      --subject string      glob over the token's sub claim (* matches anything); the namespace (group or owner) must be literal, e.g. project_path:mygroup/*:... or repo:myorg/*:...
```

#### qt ci policy ls

```text
List CI trust policies (admin)

Usage:
  qt ci policy ls [flags]

Flags:
  -h, --help   help for ls
```

#### qt ci policy rm

```text
Remove a CI trust policy (admin); revokes the tokens exchanged under it

Usage:
  qt ci policy rm <id> [flags]

Flags:
  -h, --help   help for rm
```

### qt ci setup

```text
Run inside the repo. Derives everything from the repo and the board qt
resolves here:

  - the remote (origin, else the only one): host and project path;
  - the default branch, from the remote's HEAD (--branch overrides);
  - the issuer: https://gitlab.com, https://<host> for a self-hosted
    GitLab, or GitHub Actions';
  - the audience: the board's URL.

Then it:

  1. registers a trust policy for exactly the default branch (admin):
     GitLab project_path:<path>:ref_type:branch:ref:<branch> with
     ref_protected=true, GitHub repo:<owner>/<repo>:ref:refs/heads/<branch>.
     An identical policy is reused; a conflicting one is refused. Not an
     admin: it prints the qt ci policy add command for one to run.
  2. writes the CI config, naming no hostname (the URL comes from the
     CUTIE_SERVER_URL CI variable). GitLab: .gitlab/ci/qt.yml (a copy of
     qt's component) and an include in .gitlab-ci.yml, appended without
     touching the rest. GitHub: .github/actions/setup-qt (a copy of qt's
     action) and .github/workflows/qt-done.yml. A copy that exists and
     differs is refused with a diff, unless --force.
  3. prints what's left for you: the command that sets CUTIE_SERVER_URL
     (never run for you), and committing the changed files.

If the server doesn't allow the issuer (a self-hosted GitLab its operator
hasn't allowed), it stops before writing any file and says what the
operator must do. --dry-run shows all of it and changes nothing.

Usage:
  qt ci setup gitlab|github [flags]

Examples:
  qt ci setup gitlab
  qt ci setup github --dry-run

Flags:
      --branch string      the branch whose merges complete tickets (default: the remote's default branch)
      --dry-run            show the derived values, the policy and the file changes; change nothing
      --force              replace qt's CI files when they exist and differ
  -h, --help               help for setup
      --principal string   who the CI job acts as (default gitlab-ci or github-ci)
      --scope string       the job's scope: read or write (default "write")
```

## qt label

```text
List the workspace's labels

Usage:
  qt label [flags]
  qt label [command]

Available Commands:
  ls          List labels with usage counts

Flags:
  -h, --help   help for label
Use "qt label [command] --help" for more information about a command.
```

### qt label ls

```text
List labels with usage counts

Usage:
  qt label ls [flags]

Examples:
  qt label ls

Flags:
  -h, --help   help for ls
```

## qt member

```text
List, add and remove workspace members

Usage:
  qt member [flags]
  qt member [command]

Available Commands:
  add         Add a member (admin), or re-add a former one; no credentials are made
  ls          List members: who can be assigned (--all adds former members)
  rm          Remove a member (admin): revokes their credentials, unassigns their open tickets (--to reassigns them), releases their leases

Flags:
  -h, --help   help for member
Use "qt member [command] --help" for more information about a command.
```

### qt member add

```text
Add a member (admin), or re-add a former one; no credentials are made

Usage:
  qt member add <principal> [flags]

Examples:
  qt member add anna

Flags:
  -h, --help   help for add
```

### qt member ls

```text
List members: who can be assigned (--all adds former members)

Usage:
  qt member ls [flags]

Flags:
      --all    include former members
  -h, --help   help for ls
```

### qt member rm

```text
Remove a member (admin): revokes their credentials, unassigns their open tickets (--to reassigns them), releases their leases

Usage:
  qt member rm <principal> [flags]

Examples:
  qt member rm anna --to bob           # reassign her open tickets to bob

Flags:
  -h, --help        help for rm
      --to string   a current member who takes over their todo and active tickets (default: unassign them)
```

## qt project

```text
List and create projects (each owns a ticket id prefix)

Usage:
  qt project [flags]
  qt project [command]

Available Commands:
  add         Create a project (admin): its prefix starts every ticket id, e.g. AUTH-12
  ls          List projects (each owns a ticket id prefix)

Flags:
  -h, --help   help for project
Use "qt project [command] --help" for more information about a command.
```

### qt project add

```text
Create a project (admin): its prefix starts every ticket id, e.g. AUTH-12

Usage:
  qt project add <PREFIX> <name> [flags]

Examples:
  qt project add AUTH "Authentication"   # tickets become AUTH-1, AUTH-2, ...

Flags:
  -h, --help   help for add
```

### qt project ls

```text
List projects (each owns a ticket id prefix)

Usage:
  qt project ls [flags]

Flags:
  -h, --help   help for ls
```

## qt status

```text
List the workspace's statuses

Usage:
  qt status [flags]
  qt status [command]

Available Commands:
  ls          List statuses

Flags:
  -h, --help   help for status
Use "qt status [command] --help" for more information about a command.
```

### qt status ls

```text
List statuses

Usage:
  qt status ls [flags]

Examples:
  qt status ls

Flags:
  -h, --help   help for ls
```

## qt workspace

```text
Describe the board: its vocabulary and counts

Usage:
  qt workspace [flags]
  qt workspace [command]

Available Commands:
  show        Projects, statuses, labels and settings
  stats       Workspace counts: by status, ready, blocked, leased

Flags:
  -h, --help   help for workspace
Use "qt workspace [command] --help" for more information about a command.
```

### qt workspace show

```text
Projects, statuses, labels and settings

Usage:
  qt workspace show [flags]

Flags:
  -h, --help   help for show
```

### qt workspace stats

```text
Workspace counts: by status, ready, blocked, leased

Usage:
  qt workspace stats [flags]

Flags:
  -h, --help   help for stats
```

## qt auth

```text
Log in to a cutie server (the global login used outside local boards)

Usage:
  qt auth [flags]
  qt auth [command]

Available Commands:
  login       Sign in to a server through the browser (or with a token), and optionally pick a default project
  logout      Forget the saved login (the token is not revoked on the server)
  status      Show the login and who the server says you are: URL, principal, workspace, scope, default project and the masked token

Flags:
  -h, --help   help for auth
Use "qt auth [command] --help" for more information about a command.
```

### qt auth login

```text
Signs in through the browser: qt shows a link and a code, you approve it in
the web UI (signed in), and qt gets a token of its own, named for this
machine. Signing in again from this machine replaces that token; it stops
working after 90 days unused, or when revoked in Settings -> Agent tokens.

With --token or --token-stdin, or when the server has no browser sign-in
(no OIDC), it uses a token you paste instead.

Saves the login in the user's cutie config (~/.config/cutie/config.json, mode 0600)
after checking the token against the server and the project against its
projects. Prompts for what the flags leave out when run in a terminal.

Signing in again to the same server URL keeps the saved default project
unless --project is given; --project '' clears it.

Usage:
  qt auth login [flags]

Examples:
  qt auth login --url https://cutie.example.com
  qt auth login --url https://cutie.example.com --token-stdin < token.txt

Flags:
      --device           sign in through the browser only: fail rather than ask for a token
  -h, --help             help for login
      --no-browser       print the sign-in link without opening a browser
      --project string   default project prefix for repos with no mapping (kept on signing in again to the same URL; '' clears it)
      --token string     API token (prefer --token-stdin: flags show up in ps and shell history)
      --token-stdin      read the token from stdin
      --url string       server URL, e.g. https://cutie.example.com
```

### qt auth logout

```text
Forget the saved login (the token is not revoked on the server)

Usage:
  qt auth logout [flags]

Flags:
  -h, --help   help for logout
```

### qt auth status

```text
Show the login and who the server says you are: URL, principal, workspace, scope, default project and the masked token

Usage:
  qt auth status [flags]

Flags:
  -h, --help   help for status
```

## qt config

```text
Repo settings live in the user's cutie config, never in the repo. A repo is
identified by its origin (or only) remote, so every clone and worktree shares
them; a repo with no remote is identified by its git directory.

Usage:
  qt config [flags]
  qt config [command]

Available Commands:
  set         Set a repo setting
  show        Show the board, project and identity qt resolves to here, and why
  unset       Remove a repo setting

Flags:
  -h, --help   help for config
Use "qt config [command] --help" for more information about a command.
```

### qt config set

```text
Set a repo setting

Usage:
  qt config set [flags]
  qt config set [command]

Available Commands:
  project     Make PREFIX this repo's default project (for new, claim, ls and watch)

Flags:
  -h, --help   help for set
Use "qt config set [command] --help" for more information about a command.
```

#### qt config set project

```text
Make PREFIX this repo's default project (for new, claim, ls and watch)

Usage:
  qt config set project <PREFIX> [flags]

Examples:
  qt config set project AUTH           # for a repo that uses a server, not a local board

Flags:
  -h, --help   help for project
```

### qt config show

```text
Show the board, project and identity qt resolves to here, and why

Usage:
  qt config show [flags]

Flags:
  -h, --help   help for show
```

### qt config unset

```text
Remove a repo setting

Usage:
  qt config unset [flags]
  qt config unset [command]

Available Commands:
  project     Remove this repo's default project

Flags:
  -h, --help   help for unset
Use "qt config unset [command] --help" for more information about a command.
```

#### qt config unset project

```text
Remove this repo's default project

Usage:
  qt config unset project [flags]

Flags:
  -h, --help   help for project
```

## qt init

```text
Creates .cutie/db with the default statuses and one project, and adds .cutie/ to the
.gitignore next to it. The default place is next to the main checkout's .git
(a linked worktree uses its main checkout's board), else the current
directory. qt then finds the board from anywhere in the repo and runs a small
daemon next to it that every qt process and qt mcp session shares.

Usage:
  qt init [flags]

Examples:
  qt init                              # a local board next to this repo
  qt init --prefix AUTH --name Auth -y

Flags:
  -h, --help            help for init
      --name string     the project's name (default "Main")
      --path string     directory for the board's .cutie/ (default: next to the main checkout's .git, else here)
      --prefix string   the project's ticket id prefix (T-1, T-2, ...) (default "T")
  -y, --yes             don't ask to confirm
```

## qt mcp

```text
qt mcp is an MCP server on stdin/stdout for agents (e.g. claude mcp add
cutie -- qt mcp). It finds the board the way every qt command does:
a local board through its daemon (no token; --as names this session's agent),
else the global login's server with its token and the repo's project as the
session's default project. It never creates a board: run qt init first.

qt mcp setup registers it with Claude Code or OpenCode in one command.

Usage:
  qt mcp [flags]
  qt mcp [command]

Available Commands:
  setup       Register qt mcp as the cutie MCP server in Claude Code, OpenCode or Codex, signing in first if needed

Flags:
  -h, --help   help for mcp
Use "qt mcp [command] --help" for more information about a command.
```

### qt mcp setup

```text
Registers a cutie MCP server that runs qt mcp, in each client named
(default: every supported client on PATH).

In a repo with a local board (qt init) it writes this repo's entry: Claude
Code's local scope (private to you, and seen from the repo's worktrees too),
OpenCode's opencode.json and Codex's .codex/config.toml in the repo. No
sign-in is needed.

Anywhere else it signs in first (qt auth login, through the browser, which
asks for the server's URL) unless there is a working login, then writes the
user-level entry, which serves every repo: qt mcp finds the board per
directory, as every qt command does. One sign-in serves the CLI and MCP.

--scope local|project|user picks the entry instead: project is .mcp.json,
opencode.json and .codex/config.toml, for a team to commit. A repo's entry uses the same name
as the user one, so it overrides it there; --as and --env set what this
repo needs.

Claude Code is configured through claude mcp, OpenCode through opencode mcp
add, Codex through codex mcp (a repo's entry with CODEX_HOME set to its
.codex; Codex reads it only in a project it trusts). An existing cutie entry (e.g. a URL with a pasted token) is
replaced, and the change shown with tokens masked; --dry-run only shows it.
Entries with other names are never touched. For OpenCode, a repo's setup
also turns on the mcp_skills experiment (experimental.mcp_skills: true in
the repo's opencode.json), so release builds load the board's skills; one
set to false yourself is left alone, with a line saying so. A user-level
setup never edits the global opencode config: until the flag goes GA, set
experimental.mcp_skills yourself to load the board's skills.

Usage:
  qt mcp setup [claude|opencode|codex]... [flags]

Examples:
  qt mcp setup claude                  # this repo's board, or sign in to a server first
  qt mcp setup claude codex opencode --scope project   # entries a team can commit
  qt mcp setup --dry-run

Flags:
      --dry-run           show the change without signing in or writing anything
  -e, --env stringArray   in a repo's entry: an environment variable for qt mcp, KEY=VALUE (repeatable)
  -h, --help              help for setup
      --no-browser        print the sign-in link without opening a browser
      --scope string      the entry to write: local (this repo, private), project (.mcp.json / opencode.json / .codex/config.toml) or user (every repo); default local with a local board here, else user
      --url string        server to sign in to when there is no login, e.g. https://cutie.example.com
```

## qt ui

```text
Serves the web UI for this repo's local board (qt init) and opens it in the
browser. It listens on 127.0.0.1 on a free port (--addr to choose) and prints a
URL with a key: opening it gives that browser the board, as admin, acting as
--as (CUTIE_AS, default $USER). The key lasts until qt ui stops.

A server's board has its own web UI at the server's URL; qt ui is for local
boards only. An --addr that isn't loopback puts the board on the network,
unencrypted: qt ui warns before it serves.

Usage:
  qt ui [flags]

Examples:
  qt ui                                # opens the local board in the browser
  qt ui --addr 127.0.0.1:7070 --no-open

Flags:
      --addr string   listen address, host:port (port 0: a free one); anything but loopback reaches the network, unencrypted (default "127.0.0.1:0")
  -h, --help          help for ui
      --no-open       print the URL without opening a browser
```

## qt admin

```text
Administer workspaces, tokens and invites, verify and back up (operates on the data directory directly)

Usage:
  qt admin [flags]
  qt admin [command]

Available Commands:
  backup      Write a consistent snapshot of a workspace (VACUUM INTO)
  healthcheck Exit 0 if the local server's /healthz answers (for container HEALTHCHECKs)
  invite      List, add and remove sign-in invites
  token       List, mint, rotate and revoke API tokens
  verify      Replay the event log and check it reproduces the stored projections
  workspace   List and create workspaces

Flags:
      --data string   data directory (env CUTIE_DATA) (default "./data")
  -h, --help          help for admin
Use "qt admin [command] --help" for more information about a command.
```

### qt admin backup

```text
Write a consistent snapshot of a workspace (VACUUM INTO)

Usage:
  qt admin backup <workspace> <dest-file> [flags]

Examples:
  qt admin backup acme ./acme-before-upgrade.db

Flags:
  -h, --help   help for backup
```

### qt admin healthcheck

```text
Exit 0 if the local server's /healthz answers (for container HEALTHCHECKs)

Usage:
  qt admin healthcheck [flags]

Flags:
  -h, --help                   help for healthcheck
      --internal-addr string   the server's internal listen address (env CUTIE_INTERNAL_ADDR) (default "127.0.0.1:9090")
```

### qt admin invite

```text
List, add and remove sign-in invites

Usage:
  qt admin invite [flags]
  qt admin invite [command]

Available Commands:
  add         Invite someone to sign in through the identity provider
  ls          List invites, pending or bound
  rm          Remove an invite: signs them out and revokes their tokens

Flags:
  -h, --help   help for invite
Use "qt admin invite [command] --help" for more information about a command.
```

#### qt admin invite add

```text
Invite someone to sign in through the identity provider

Usage:
  qt admin invite add <workspace> <email> [flags]

Examples:
  qt admin invite add acme anna@example.com --scope admin

Flags:
  -h, --help               help for add
      --principal string   who they act as (default: the email's local part)
      --scope string       read, write or admin (default "write")
```

#### qt admin invite ls

```text
List invites, pending or bound

Usage:
  qt admin invite ls <workspace> [flags]

Flags:
  -h, --help   help for ls
```

#### qt admin invite rm

```text
Remove an invite: signs them out and revokes their tokens

Usage:
  qt admin invite rm <workspace> <email|id> [flags]

Flags:
  -h, --help   help for rm
```

### qt admin token

```text
List, mint, rotate and revoke API tokens

Usage:
  qt admin token [flags]
  qt admin token [command]

Available Commands:
  add         Mint an API token (printed once)
  ls          List tokens
  rm          Revoke a token
  rotate      Replace a token's secret (the new token is printed once)

Flags:
  -h, --help   help for token
Use "qt admin token [command] --help" for more information about a command.
```

#### qt admin token add

```text
Mints a token that acts as <principal> and prints it once. A token made here has no owner, so only admins see it (Agent tokens → All, or qt admin token ls). With --name, leases the token takes carry the name as their agent, and the web UI shows that name with the holder (the principal) under it on the Agent View and after it on lease bars. Without --name, it shows the holder alone.

Usage:
  qt admin token add <workspace> <principal> [flags]

Examples:
  qt admin token add acme anna --scope write    # printed once
  qt admin token add acme root --scope admin
  qt admin token add acme anna --name fizz      # anna's agent "fizz"

Flags:
  -h, --help           help for add
      --name string    the token's name: the agent identity its leases carry
      --scope string   read, write or admin (default "write")
```

#### qt admin token ls

```text
List tokens

Usage:
  qt admin token ls <workspace> [flags]

Flags:
  -h, --help   help for ls
```

#### qt admin token rm

```text
Revoke a token

Usage:
  qt admin token rm <workspace> <token-id> [flags]

Flags:
  -h, --help   help for rm
```

#### qt admin token rotate

```text
Mints a token with the same principal, owner, scope and name and revokes the old one, in one transaction. Membership, assignments and leases are untouched, so it works with the server running or not. Use it, not rm then add, to replace a credential.

Usage:
  qt admin token rotate <workspace> <token-id> [flags]

Examples:
  qt admin token ls acme
  qt admin token rotate acme 4b8901216809

Flags:
  -h, --help   help for rotate
```

### qt admin verify

```text
Safe to run against a live server's data directory (read-only use of the tenant DB).
With no workspace it verifies a local board: --db, CUTIE_DB, or the .cutie/db found from here.

Usage:
  qt admin verify [workspace] [flags]

Examples:
  qt admin verify acme
  qt admin verify --db ./acme-before-upgrade.db

Flags:
      --db string   a local board's db (.cutie/db)
  -h, --help        help for verify
```

### qt admin workspace

```text
List and create workspaces

Usage:
  qt admin workspace [flags]
  qt admin workspace [command]

Available Commands:
  add         Create a workspace
  ls          List workspaces

Flags:
  -h, --help   help for workspace
Use "qt admin workspace [command] --help" for more information about a command.
```

#### qt admin workspace add

```text
Create a workspace

Usage:
  qt admin workspace add <name> [flags]

Examples:
  qt admin workspace add acme

Flags:
  -h, --help   help for add
```

#### qt admin workspace ls

```text
List workspaces

Usage:
  qt admin workspace ls [flags]

Flags:
  -h, --help   help for ls
```

## qt serve

```text
Run the API server

Usage:
  qt serve [flags]

Examples:
  qt serve                             # :8080, data in ./data
  qt serve --addr :8080 --data /var/lib/cutie --backup-dir /var/lib/cutie/backups
  qt serve --oidc-issuer https://accounts.example.com --oidc-client-id cutie --oidc-name Example
                                       # with CUTIE_OIDC_CLIENT_SECRET set

Flags:
      --addr string              public listen address (env CUTIE_ADDR) (default ":8080")
      --backup-dir string        write periodic consistent snapshots of active workspaces here (ship with rclone/aws s3 sync)
      --backup-every duration    snapshot interval (default 15m0s)
      --backup-keep int          snapshots to keep per workspace (default 8)
      --blob-bucket string       S3 bucket for attachment bytes; the S3 blob store is used when AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY are set (env CUTIE_BLOB_BUCKET)
      --ci-issuer strings        a self-hosted CI provider's OIDC issuer that CI trust policies may name, e.g. https://gitlab.example.com; repeatable (env CUTIE_CI_ISSUERS, comma-separated). https://gitlab.com and GitHub Actions are always allowed
      --data string              data directory (env CUTIE_DATA) (default "./data")
      --handoff-hold duration    while another server holds the data directory, hold requests this long for it to hand over (env CUTIE_HANDOFF_HOLD) (default 15s)
  -h, --help                     help for serve
      --hooks-allow-private      let outbound webhooks reach loopback, private and link-local addresses, e.g. a self-hosted GitLab on the LAN (env CUTIE_HOOKS_ALLOW_PRIVATE=1)
      --idle-evict duration      unload workspaces idle this long (default 30m0s)
      --insecure-token-minting   INSECURE: let a token, or a browser signed in with one, mint and rotate tokens and approve device sign-ins and MCP clients, as without OIDC you otherwise can't; a leaked token's tokens then outlive its revocation until its owner's tokens are revoked (env CUTIE_INSECURE_TOKEN_MINTING=1)
      --internal-addr string     metrics/pprof listen address; empty disables (default "127.0.0.1:9090")
      --log-level string         debug, info, warn, error (default "info")
      --no-ui                    do not serve the web admin at / (env CUTIE_NO_UI=1)
      --oidc-client-id string    OpenID Connect client id (env CUTIE_OIDC_CLIENT_ID)
      --oidc-issuer string       OpenID Connect issuer URL for web sign-in; needs --oidc-client-id and env CUTIE_OIDC_CLIENT_SECRET (env CUTIE_OIDC_ISSUER)
      --oidc-name string         the provider's name on the sign-in button, e.g. GitLab (env CUTIE_OIDC_NAME)
      --pprof                    serve /debug/pprof on the internal listener (unauthenticated; env CUTIE_PPROF=1)
      --s3-path-style            address the blob bucket path-style (<endpoint>/<bucket>), as most S3-compatible servers need (env CUTIE_S3_PATH_STYLE=1)
      --sync string              durability: full (fsync per commit; survives power loss) or normal (survives process crash only) (default "full")
      --trusted-proxy            trust the last X-Forwarded-For hop as the client's address (shown when approving a device sign-in); set it only behind a reverse proxy that sets that header (env CUTIE_TRUSTED_PROXY=1)
```

---

This page is generated. Change the text in the Go source (a command's help, or
its examples in `cmd/qt/examples.go`), then run `make build && npm run gen:cli`
in `site/`.
