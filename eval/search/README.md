# Search eval data

The data for `make eval-search` (`cmd/qteval`; method and results in
`docs/design.md` §12, "Search eval"). It asks: can an agent find a ticket it
only half-remembers?

| File | What |
|---|---|
| `corpus/<project>.json` | 360 realistic tickets (60 per project, 247 comments), each with a `key`. Every case's target is one of these. |
| `noise.json.gz` | 15,000 templated tickets that reuse the projects' vocabulary, so common words compete as they do on a real board. |
| `cases-<writer>.json` | 360 cases per writer: a target, the kind of recollection, the recollection itself, and three queries (a first search and two fallbacks). |
| `baseline.json` | The last recorded run (`make eval-search EVALFLAGS=-update`). The report shows deltas against it. |
| `briefs/` | The instructions the agents were given to make all of the above. |

`qteval` also adds 5,000 qtsim-style tickets (a frozen copy of qtsim's generator)
and loads everything in one seeded order, so every run gets the same ticket ids.

## How it was made (2026-11-15, T-70)

Every step except the noise used fresh agents that saw only their own inputs:

1. **Corpus:** one agent per project wrote 60 tickets (`briefs/corpus.md`). The projects are a
   payments service (ledger), a field-technician mobile app (atlas), a data platform (pipeline),
   infra, an LLM-agent platform (relay), and a tracker much like this one (tracker).
2. **Noise:** one agent per domain wrote a seeded generator over that domain's vocabulary
   (`briefs/noise.md`). The generated tickets are checked in, not the generators, so runs never
   depend on Python.
3. **Recollections:** for every third ticket (120 targets), an agent that read the project wrote
   three recollections (`briefs/recollections.md`):
   - `gist`: what you'd remember a week later;
   - `detail`: a specific fact, often one that lives only in a comment;
   - `request`: a teammate asking in their own words.
4. **Queries:** written **blind**. Agents that saw only the shuffled recollections and the verbatim
   `query_tickets` description wrote three searches each (`briefs/queries.md`): one Sonnet and
   one Haiku writer set. They were never told how matching works, because real agents aren't
   told either.

`briefs/agentic.md` is an optional end-to-end check that `qteval` doesn't run:

- blind agents find tickets with the real CLI (`$QT` is a read-only `qt` wrapper that logs each
  call);
- they are graded on their answers and on the number of calls.

It costs model calls and varies run to run.

## Using it

- To avoid tuning to the test, tune search changes against the **haiku** cases and judge them on
  **sonnet**.
- When the data changes, record a new baseline in its own commit.
- To add cases, follow the briefs. Keep the query writers blind: they get only the recollection
  and the tool description.
