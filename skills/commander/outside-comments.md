# Outside comments

Read this on your first `COMMENT` wake (*Outside comments* in the commander
skill points here).

Other people comment on the tickets you run. Say alice's agent notices its
ticket overlaps bob's and comments on bob's ticket instead of messaging bob.
bob's commander has to get that to the worker building it. Each person runs on
their own token and their workers share it, so `--exclude-actor me` drops your
own comments and your workers' (not outcomes), and keeps everyone else's. The
team rule *Outside comments: exclude* says what to exclude (`none` drops nothing).

`watch.sh` delivers them as `COMMENT 16:45:39 T-12 alice commented: <body>`,
for any ticket in its `--ids`, minus what the team rule excludes.

**Judge each comment:** does it change what the worker should build? A "+1",
a question to someone else or your own worker's note doesn't: ignore it. If
it does, read it whole (`get_ticket`, `+comments`) and **send** it to that
ticket's live worker:

> Outside comment on T-12 from alice (comment 214), relayed by the commander:
> <the comment, verbatim>
> It takes precedence over the ticket body where they conflict. If it
> contradicts work you have already done, stop and report the conflict to
> me; don't rework silently.

- A worker at a gate gets it through the gate's answer (approve with
  feedback), never as a message typed into the gate.
- A worker that has already reported doesn't get it: weigh it at the
  hand-off (send the ticket back, or put it in the next stage's brief).
- A worker that reports a conflict with work already done is at a **gate**
  (*Gates*).
- Comment on the ticket only when the relay changes the approved plan.
