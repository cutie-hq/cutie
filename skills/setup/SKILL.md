---
name: setup
description: Set up cutie's skills for this repo and this machine - draft or update the repo's CUTIE.md (the team's rules for commander and label conventions for cutie) from the board and the repo, and install the scripts commander runs. Use after connecting the cutie MCP server, for "set up cutie" or "tailor the cutie skills". Commander reruns the scripts part itself when its copy is missing or stale.
---

# setup

cutie's skills (`skill`, commander, review-loop, review,
qa, mr-review, pair and this one) come from the cutie MCP server, the same for
every team. Two things make them work here, and you can do either one alone:

1. **Team settings**: the repo's `CUTIE.md`, which the skills read over
   their defaults. Once per repo, and again when the team's choices change.
2. **commander's scripts**: a local copy of the scripts it runs. Once per
   machine; commander follows §2 itself when the copy is missing or stale.

Asked for one ("the scripts are stale"), do that one. Otherwise do both.

## 1. Team settings: `CUTIE.md`

The file sits at the repo root (`git rev-parse --show-toplevel`), beside
AGENTS.md. Its shape:

```markdown
# cutie

Team settings read by the cutie MCP server's skills; they override those
skills' defaults. Edit by hand or rerun the setup skill.

## Team rules

| Rule | Value |
|---|---|
| Complete on merge | on |

## Labels

This repo's tickets go in project `T` (Main). ...
```

- **Team rules** holds rows of commander's *Team rules* table, with the same
  Rule names. A row here replaces that default. Leave out any row the team keeps
  as the default.
- **Labels** is prose that adds to the `skill` skill's *Labels* section and
  wins where the two differ: which project this repo uses, and the team's own
  labels and what they route.

The skills read, highest first: `CUTIE.local.md`, `CUTIE.md`, then team rules
and label conventions in the repo's instruction file (AGENTS.md, CLAUDE.md),
then their own defaults. `CUTIE.local.md` is a person's own variations, beside
`CUTIE.md` and the same shape: its *Team rules* rows override `CUTIE.md`'s by
name, and its *Labels* add to them and win.

**An old `.claude/cutie.md`** is no longer read. If one exists, offer to move
it: a tracked one (`git ls-files`) to `CUTIE.md` with `git mv`; for an
untracked one, ask whether it becomes the team's `CUTIE.md` or the person's
`CUTIE.local.md`. If that file already exists, merge the old rows into it
instead and remove the old file. Then carry on with its contents as the draft.

**Draft it from what you can read.** Read `describe_workspace` (statuses,
labels, projects), the repo's instruction file (CLAUDE.md, AGENTS.md) and README,
commander's *Team rules* defaults, and any existing `CUTIE.md` and
`CUTIE.local.md`.
Then decide each of these, stating a row only where the team differs from the
default:

- **Stage skills**: which statuses run which stage skill.
- **QA runs for**: which label marks UI-visible changes. QA runs after review.
  On a board with no QA status it runs in the review status, so don't ask the
  team to add one.
- **Active column**: by default the board's first active status with no stage
  skill (e.g. `in_progress`), where tickets sit while being implemented. Keep
  that unless the team says otherwise.
- **Complete on merge**: on when the repo's CI runs `qt done --merged` after
  merges to the default branch. Close-out then leaves the ticket in the status
  of its last stage, unleased, for that job to complete. Off otherwise.
- **Worktree setup**: the command that makes a fresh worktree of this repo ready
  to work in (gitignored dependencies, generated files). Look for a setup script
  or a documented bootstrap command and propose it. If there is none, ask whether
  a fresh worktree needs setup, and offer to draft a script at the repo root
  (idempotent, quiet on success, safe to rerun in an existing worktree). Else
  `none`.
- **Merge request**: the repo's convention, from its instruction file.
- **Merge request review**: whether a review bot answers this repo's merge
  requests. Look for its config in the repo (`.cubic.yaml`,
  `.coderabbit.yaml`, ...) and for a bot's reviews and checks on recent merged
  merge requests (the host's CLI). Found one: propose the row for the mr-review
  worker commander runs at close-out. Its value names the bot; how its review
  starts (by itself, or on a trigger comment); the commands to wait for it, read
  its findings, reply in a thread and resolve it; what a clean pass looks like
  (some bots post no review, only a check on the commit); and how to read a
  failed CI job. None found: leave the row out (the default is `none`).
- **Models and efforts** for each worker (Implement, QA, Review, Conflict
  resolution). Propose the defaults for the agent you are running in: Claude
  Code (CLI or desktop app) defaults to Anthropic models (commander's
  `claude:` values); Codex defaults to OpenAI models (GPT-6.1 Sol, at
  commander's `codex:` values); OpenCode defaults to GLM 5.3, at commander's
  `opencode:` values; key each value by its agent (`codex:` under Codex,
  `opencode:` under OpenCode). GLM 5.3's variants are low, high and max only —
  it has no medium or xhigh, so every stage uses high.
  Give one value per agent when the team's workers run on more than one
  (`claude: Opus, high · opencode: GLM 5.3, high`). Ask which the team
  wants.
- **Project**: when the workspace has several projects, ask which one this
  repo's tickets go in and say so under *Labels*. If the `qt` CLI is installed
  and the board is hosted (a local board, from `qt init`, has no project
  mapping), also run `qt config set project <PREFIX>` in the repo so its
  commands default to it.

Ask only what you can't read. Show the draft, confirm it, write it, and suggest
committing it so every teammate and every worktree gets it. Rows a person wants
only for themselves go in `CUTIE.local.md` instead, when they ask. When you
create that file, add `CUTIE.local.md` to the repo's `.gitignore`, and say that
worktrees see it only if the repo's worktree setup command copies it in.

## 2. commander's scripts

commander runs `watch.sh` and each backend's watcher (e.g.
`backends/herdr-phase-done.sh`). A served skill has no files on disk, so the
scripts run from a local copy in one fixed place per user:

```bash
${XDG_DATA_HOME:-$HOME/.local/share}/cutie/commander/
```

1. Read `skill://commander/scripts.sha256` from the cutie MCP server.
   It lists each script's path within the skill and its sha256.
2. Read each listed script (`skill://commander/<path>`). Write it to the same
   relative path under that directory, byte for byte: no reformatting, and no
   whitespace or final-newline changes. Write the manifest beside them as
   `scripts.sha256`. Write each file to a temp name of your own beside its
   target (`watch.sh.new.<random>`), then `mv -f` it over the old one, so a
   running `watch.sh` keeps the old file.
3. Verify in that directory: `sha256sum -c scripts.sha256` (macOS:
   `shasum -a 256 -c scripts.sha256`). Rewrite any file that fails, once, the
   same way. If it still fails, report it and stop.

The scripts are product code, not settings: don't edit the local copies. A
changed copy reads as stale, and this skill (or commander) overwrites it.
Changes go upstream into cutie's `skills/commander/`.

## Finish

Report what you wrote, which rows differ from the defaults, and whether the
scripts verified.
