---
title: "Complete tickets on merge"
description: "Mark tickets done when their merge request lands, from CI, with no stored secret."
sidebar:
  order: 5
---

Run `qt done --merged` in a job on your default branch, after merges, and a
ticket reaches done when its code lands rather than when its merge request
opens, so dependents unblock only once the code they need is merged. The rule
lives in your CI config: the server has no inbound webhooks.

`--merged[=rev]` (default `HEAD`) reads the commit's subject line:

1. A merge commit names the merged branch: GitLab `Merge branch 't-12-x' into
   'main'`, GitHub `Merge pull request #3 from owner/t-12-x` → T-12 (the same
   branch naming as everywhere else in `qt`). It also brings in **the ticket
   ids in parentheses in the subjects of the commits it merges**
   (`git log <rev>^1..<rev>^2`), so an MR that carries several tickets
   completes them all. Commits already on main are never read, even when
   main was merged into the branch.
2. Otherwise (squash or fast-forward), the ticket ids in parentheses in the
   subject: `fix(cli): strip the path (T-12)`, `(T-12, T-13)`.

Bodies are never read, since squash bodies mention other tickets. The
convention: a `(T-12)` in a commit subject says the commit belongs to T-12,
and merging it finishes T-12. To mention a ticket a commit doesn't finish,
leave out the parentheses (`prep for T-12`). Each id completes once, and
stderr names where each came from (the merged branch, or a commit's hash).

`--merged=<from>..<to>` reads every merge a push brings in: each commit
along `<to>`'s first parents after `<from>`, as above, never reading what
was already on the branch at `<from>`. An empty or all-zero `<from>` (CI's
previous tip on a branch's first push or a manual run) reads `<to>` alone,
and an empty `<to>` is `HEAD`. A range needs the history back to `<from>`:
a `<from>` the clone doesn't have is an error. A shallow clone reads a
merge's subject only (with a note when the clone holds the merge's parents;
at depth 1 it can't tell the commit is a merge).

No ticket in the commit, or an id the board doesn't have, is a note and exit
0: a merge never fails the pipeline over it. A rerun is a no-op. `qt advance
--merged --to <status>` moves the ticket to a named status instead (`--to` is
required, so a retried job doesn't advance it twice). It is
always explicit, never a fallback: `qt done` with no id on `main` doesn't
guess. Name an earlier commit as `--merged=HEAD~1` (with `=`; a separate word
is read as a ticket id and refused).

Run the job independently of the rest of the pipeline (`needs: []` on
GitLab; its own workflow on GitHub): the merge is the fact, whatever tests,
builds or deploys do on main. A merge no pipeline ran for (`[skip ci]`, a
cancelled pipeline) isn't caught. Retrying the pipeline on main completes
the tip, and `qt done --merged=<from>..<to>` by hand covers the rest.

The job authenticates with `CUTIE_URL` and `CUTIE_TOKEN` (a `write` token, kept as
a masked CI secret), and needs `qt` on its `PATH` (build it as in *Build &
test*):

```yaml
# .gitlab-ci.yml
ticket-done:
  stage: .post
  needs: []                     # run whatever the other jobs do
  variables: { GIT_DEPTH: "0" } # the range needs the history
  rules: [{ if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH }]
  script: qt done --merged="$CI_COMMIT_BEFORE_SHA..$CI_COMMIT_SHA"
```

```yaml
# .github/workflows/ticket-done.yml
on:
  push:
    branches: [main]
jobs:
  ticket-done:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with: { fetch-depth: 0 }
      - run: qt done --merged="$BEFORE..$GITHUB_SHA"
        env:
          BEFORE: ${{ github.event.before }}
          CUTIE_URL: ${{ vars.CUTIE_URL }}
          CUTIE_TOKEN: ${{ secrets.CUTIE_TOKEN }}
```

The `commander` skill pairs with this: turn on its *Complete on merge* team
rule (in `.claude/cutie.md`, see [Agent skills](/docs/guides/skills/)) and close-out leaves each ticket in the status of its last stage,
unleased, instead of completing it, for this job to complete on merge.
