# Pairing (commander)

The commander skill's *Pairing*, for when the human takes it up. *Leases*,
*Per ticket*, *Briefs*, *Waiting*, *Review* and *Gates* are its sections.

You keep the lease throughout, as for every other worker, and make every
status move; the pairing agent never claims, advances or releases.

1. **stop** the ticket's workers. **Keep its lease**: the ticket stays in
   `watch.sh`'s `--ids`, which keeps renewing it. After close-out (a done,
   unleased ticket), reopen it with a plain `advance(T-n, to: "<Active
   column>")`, `claim` it there, and arm `watch.sh` with it in `--ids`
   (close-out stopped it) before step 2. A ticket the pairing will build that
   isn't in the Active column yet: `advance(T-n, to: "<Active column>", hold:
   true)`.
2. **start** an agent named `pair-<id>` (`pair-t12`) at the Implement
   setting, in build (not plan) mode, in the ticket's worktree when one exists
   (after close-out, create one on the branch and run *Worktree setup* in it,
   as in step 2 of *Per ticket*). **send** it a brief: "Use the pair skill
   from the cutie MCP server: pair on T-n", the lease sentence, the overlap
   line, the worktree, the branch and the process rules from *Briefs*, your
   **address** (the backend's *Park and liaison* says what it is), and "When
   you hand on, post your outcome comment, then send `Pairing done on T-n
   (comment N)` to my address." Focus it for the human. It is **not** a
   `--worker` in `watch.sh`: it sits at rest while the human looks, so the
   backend's watch would report it at rest again and again. Its message, or
   its outcome comment (`OUTCOME` from `watch.sh`), is what wakes you. Only
   an `OUTCOME` on T-n is the pairing's: `watch.sh` reports outcomes on every
   ticket in `--ids`, and workers share your token, so the actor can't tell
   them apart; the ticket id can. An `OUTCOME` on another ticket is that
   ticket's worker reporting.
3. **On `Pairing done on T-n (comment N)` or an `OUTCOME` on T-n**, whichever
   comes first (the message can arrive while `watch.sh` runs: stop that job,
   act, then re-arm from the same `--since`; act once), read that outcome
   comment:
   - **Built** (it names `Review BASE`): hold-advance to the first review
     stage (*Leases*), take that BASE as `START`, and start review (*Review*),
     then **stop** the pairing agent.
   - **Decided, not built**: **stop** the pairing agent. Then either
     `advance` to the ready status, which queues it for implementation and
     gives up your lease (*Waiting*: stop `watch.sh` first), or, when its
     implementation was already done, return it: paired on mid-review,
     hold-advance back to that stage and carry on there; after close-out,
     close it out again (stop `watch.sh`, then `complete`, or with *Complete
     on merge* on, a plain `advance` back to its last stage), since a done
     status can't be held. Which of the two isn't clear: a gate.
