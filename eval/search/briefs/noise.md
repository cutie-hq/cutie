# Domain noise for a search eval

A search eval loads ~360 realistic, hand-written tickets into a tracker together with ~20,000
background tickets. The background must compete for the same words the realistic tickets use, the
way a real team's board does: on a payments team's board, "refund" matches hundreds of tickets, not
ten. Your job: write a deterministic Python 3 script (standard library only, `random.Random(SEED)`)
that generates 3,000 background tickets for ONE domain, run it, and leave its output.

Read the domain's realistic tickets first (the file below) and harvest their vocabulary: component
and service names, file paths, table/model names, function names, error message fragments, metric
names, library names, jargon and synonyms. The background must reuse that vocabulary heavily (that
is the point), mixed with plenty of other plausible terms for the domain.

Build tickets combinatorially from large pools so they are varied:
- titles from ~25 templates x ~60 components/objects (bugs, features, chores, perf, docs; some vague
  like "Follow-up on <component>", "Flaky <test name>");
- bodies of 1-5 sentences, assembled from ~50 sentence templates with slots (error fragments, paths,
  versions, numbers, environments, people/agent names like maya, jon, priya, impl-ada, review-bo);
- ~30% of tickets get 1-3 comments from ~40 comment templates with slots ("Root cause was <x> in
  <path>", "Workaround: set <ENV_VAR>=<value>", "Dupe of the <component> one", ...).
- labels: kind:<bug|feature|chore|perf|docs> plus area:<one of ~8 areas>; status spread over
  backlog|todo|in_progress|in_review|done|cancelled (about half done); priority 0-3.
Do NOT copy any realistic ticket's specific story (its exact combination of symptom + root cause +
fix) — reuse words, not stories.

Output: a JSON array of 3,000 objects in exactly this schema, written to the output path:
  {"key":"<domain>-noise-0001","title":"...","body":"...","labels":["kind:bug","area:x"],
   "status":"done","priority":2,"comments":[{"body":"..."}]}
Comments array may be empty. Save the script next to the output as <domain>_noise.py. Do not run
servers or touch any repository. Verify the output parses with 3,000 elements and print 5 random
titles; reply with the count and those 5 titles.
