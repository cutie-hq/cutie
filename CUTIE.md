# cutie

Team settings read by the cutie MCP server's skills; they override those
skills' defaults. Edit by hand or rerun the setup skill.

## Team rules

| Rule | Value |
|---|---|
| QA runs for | label `qa:required`, "with QA" on the command, or label `area:web` |
| Complete on merge | on (no post-merge job runs yet: complete the ticket by hand once its PR merges) |
| Implement | claude: Opus, high · codex: GPT-6.1 Sol, high · opencode: GLM 5.3, high |
| QA | claude: Opus, high · codex: GPT-6.1 Sol, high · opencode: GLM 5.3, high |
| Review | claude: Opus, xhigh · codex: GPT-6.1 Sol, xhigh · opencode: GLM 5.3, high |
| Conflict resolution | claude: Opus, high · codex: GPT-6.1 Sol, high · opencode: GLM 5.3, high |
| Worktree setup | `./setup-worktree.sh` |
| Merge request | work on a branch, push it and open a pull request with `gh pr create`; never merge or push to `main`; CI must pass to merge |
| Merge request review | Cubic (`cubic-dev-ai`) reviews each GitHub PR automatically when it opens, and re-reviews on every push. Wait by polling `gh api repos/cutie-hq/cutie/commits/<head sha>/check-runs` every 30 s until the `cubic · AI code reviewer` check exists and every run on the head has completed, capped at 55 min. Not `gh event listen`: on `review.submitted` / `check_suite.status.changed` it fired for none of Cubic's check, a push or thread replies (2026-12-13). With findings it posts a review: read its inline comments (`gh api --paginate repos/cutie-hq/cutie/pulls/<N>/comments`). With none it posts no review, only the check, whose summary says `0 issues found`. Reply in each thread (`gh api -X POST repos/cutie-hq/cutie/pulls/<N>/comments/<id>/replies -f body=...`), then resolve it: list every page of thread ids with `gh api graphql --paginate -f query='query($endCursor:String){ repository(owner:"cutie-hq",name:"cutie"){ pullRequest(number:<N>){ reviewThreads(first:100,after:$endCursor){ nodes{ id isResolved comments(first:1){ nodes{ author{login} databaseId } } } pageInfo{ hasNextPage endCursor } } } } }'`, then resolve each with `gh api graphql -f query='mutation($id:ID!){ resolveReviewThread(input:{threadId:$id}){ thread{ isResolved } } }' -f id=<id>` (the id as a variable, never spliced into the query). A failed CI job: `gh run view --job <id> --log-failed`; for Playwright, download the run's `playwright` artifact and read its `trace.zip`, which shows the real failing step. Ready: Cubic's check on the head passed with no unanswered comments, and CI is green. Once no Cubic issue is left open (fixed, or a thread resolved or disputed), Cubic also submits a GitHub approval (`cubic.yaml`, T-236); the approval is a signal, not something to wait for |

## Labels

This repo's tickets go in project `T` (Main).

Labels in use: `kind:feature`, `kind:bug`, `kind:epic`; `area:api`, `area:mcp`,
`area:web`, `area:cli`, `area:skills`, `area:orchestration`; `found-in:review`
and `found-in:qa` mark defects those stages filed; `qa:required` routes a ticket
to QA; `smoke:*` marks smoke-test tickets.
