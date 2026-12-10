---
title: "CI without stored secrets"
description: "Trust policies that let a CI job exchange its OIDC token for a short-lived cutie token."
sidebar:
  order: 10
---

A CI job can call qt (for example `qt done --merged` after a merge to the
default branch) with no `CUTIE_TOKEN` secret. GitLab (`id_tokens:`) and GitHub
Actions (`permissions: id-token: write`) give every job a signed OIDC token
naming its project and branch. An admin registers a **trust policy**, and cutie
exchanges a matching job's token for a cutie token that lasts 15 minutes and
acts as the policy's principal (a non-person member such as `gitlab-ci`,
shown as the actor on the events it writes).

**One command, run inside the repo, sets it up:**

```sh
qt ci setup gitlab              # or: qt ci setup github
qt ci setup gitlab --dry-run    # show it all, change nothing
```

It derives the project path and host from the git remote (origin), the
default branch from the remote's HEAD (`--branch` overrides), the issuer
from the host, and the audience from the board `qt` uses here. Then it:

1. registers a policy for exactly the default branch (admin): GitLab
   `project_path:<path>:ref_type:branch:ref:<branch>` with
   `ref_protected=true`, GitHub `repo:<owner>/<repo>:ref:refs/heads/<branch>`,
   acting as `gitlab-ci` / `github-ci` (`--principal`, `--scope`). An
   identical policy is reused and a conflicting one refused. Without admin
   scope it prints the `qt ci policy add` command for an admin.
2. writes the CI config, with no hostname in it: the URL comes from the
   `CUTIE_SERVER_URL` CI variable, and the job stays inert until it's set.
   GitLab: a copy of qt's component as `.gitlab/ci/qt.yml`, included from
   `.gitlab-ci.yml` (appended; the rest of the file is untouched). GitHub:
   a copy of the setup-qt action in `.github/actions/setup-qt` and
   `.github/workflows/qt-done.yml`. A copy that exists and differs is
   refused with a diff, unless `--force`. Run again after upgrading qt to
   pick up a newer copy: in a repo with an older copy it shows the diff,
   and `--force` writes the new one.
3. prints what's left: the `glab variable set` / `gh variable set` command
   for `CUTIE_SERVER_URL` (it never runs them), and committing the files.

On a self-hosted GitLab the server's operator must allow the issuer first
(below); until then `qt ci setup` stops before writing anything and says so.
"Run pipeline" (GitLab) or "Run workflow" (GitHub) on the default branch
retries completion of the tip: a ticket already done stays done.

The job reads every merge a push brings in
(`qt done --merged=<before>..<sha>`) from a full clone, and it waits for no
other job (`needs: []`), so a failing test, build or deploy never skips it.
It runs in the `.post` stage, and GitLab doesn't start a pipeline
whose jobs are all in `.pre` or `.post`. A `.gitlab-ci.yml` that `qt ci setup`
creates therefore runs it in `test`. If no other job of yours runs on the
default branch (on a push, or from "Run pipeline"), add `stage: <one of your
stages>` to the include's `inputs`.

The manual steps it automates, for reference:

```sh
# GitLab: trust main of group/repo. The audience is your cutie server's URL.
qt ci policy add --issuer https://gitlab.com --audience https://cutie.example.com \
  --subject 'project_path:group/repo:ref_type:branch:ref:main' --principal gitlab-ci
# GitHub Actions
qt ci policy add --issuer https://token.actions.githubusercontent.com --audience https://cutie.example.com \
  --subject 'repo:owner/repo:ref:refs/heads/main' --principal github-ci
qt ci policy ls
qt ci policy rm cp_...          # also revokes the tokens exchanged under it
```

- `--subject` is a glob over the token's `sub` claim (`*` matches anything);
  `--claim name=glob` adds more (e.g. GitLab's `ref_protected=true`). The
  scope is `read` or `write` (the default), never admin.
- **The subject must name its namespace literally,** ending at a `/`:
  `project_path:mygroup/*:ref_type:branch:ref:main` or
  `repo:myorg/*:ref:refs/heads/main` is accepted;
  `project_path:*:…`, `project_path:mygroup*…` (also `mygroup-evil`) and
  `repo:*/myrepo:*` are refused. On gitlab.com or GitHub anyone can get a
  signed job token, with any audience they ask for, so the subject alone
  decides who gets in, and `*` crosses `/` and `:`. A wildcard *project*
  inside your own group or org stays allowed: only members create projects
  there, and forks live in the forker's namespace. Otherwise, pin it with a
  literal claim: `--claim namespace_path=mygroup` or `project_path=…`
  (GitLab), `repository_owner=myorg` or `repository=…` (GitHub).
- **Issuers:** `https://gitlab.com` and GitHub Actions are always allowed. A
  self-hosted GitLab must be allowed by whoever runs the server:
  `qt serve --ci-issuer https://gitlab.example.com` (repeatable; env
  `CUTIE_CI_ISSUERS`, comma-separated). The server fetches only the keys of
  issuers that are both allowed and named by a policy.
- **In the job,** `qt` exchanges by itself when `CUTIE_URL` is set and
  `CUTIE_TOKEN` isn't: it uses `CUTIE_ID_TOKEN` (GitLab), or asks GitHub's runner
  for a token with the server's URL as audience (`CUTIE_AUDIENCE` overrides it).
  If one token matches policies in several workspaces, set `CUTIE_WORKSPACE`.
  A refused exchange fails with what didn't match (issuer, audience, subject,
  a claim, expiry). `CUTIE_TOKEN`, when set, still wins.
- CI tokens can't mint tokens or sign in a browser, and aren't listed by
  `GET /v1/tokens`. Removing the principal (`qt member rm gitlab-ci`) removes its
  policies and revokes its tokens.
- The server serves its own `qt` binary at `GET /v1/cli`, so CI installs a
  client matching the server's version. Only the server's platform is
  available, usually linux/amd64.

**GitLab:** this repo's CI/CD component, `templates/qt.yml`, installs qt and
runs a command (by default `qt done --merged="$CI_COMMIT_BEFORE_SHA..$CI_COMMIT_SHA"`)
in `.post`, with `needs: []`, on pushes to the default branch and on
pipelines run from the UI there:

```yaml
include:
  - component: $CI_SERVER_FQDN/<group>/cutie/qt@<ref>
    inputs:
      url: https://cutie.example.com       # also the job token's audience
      # command: qt advance --merged="$CI_COMMIT_BEFORE_SHA..$CI_COMMIT_SHA" --to merging
```

**GitHub Actions:** the `actions/setup-qt` action installs qt and sets
`CUTIE_URL`, and later steps run `qt`:

```yaml
on:
  push:
    branches: [main]
permissions:
  id-token: write
  contents: read
jobs:
  ticket-done:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with: { fetch-depth: 0 }
      - uses: <owner>/cutie/actions/setup-qt@<ref>
        with:
          url: https://cutie.example.com
      - run: qt done --merged="$BEFORE..$GITHUB_SHA"
        env:
          BEFORE: ${{ github.event.before }}
```

Without a policy, the same jobs work with a masked `CUTIE_TOKEN` CI variable: a
service token an admin mints (Settings → Agent tokens with "Acts as", signed
in through the identity provider, or `qt admin token add` on the server).
