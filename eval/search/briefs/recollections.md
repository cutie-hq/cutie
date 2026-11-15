# Writing recollections for a search eval

We are testing whether an AI agent can find a ticket in a large tracker (~20,000 tickets across
several projects, one shared search box) when it does NOT have the ticket in front of it — it only
remembers something about it, or someone asks it to find it.

You will read one project's tickets (the whole file, so you know which tickets look alike) and, for
each TARGET ticket listed, write three short recollections. A separate agent that never sees the
tickets will turn your recollections into search queries, so the recollections are the only bridge.

Write them the way memory and hand-offs really work:

1. kind "gist" — what you would remember a week after reading the ticket, in one sentence, in your
   own words. Paraphrase: do not reuse the title's distinctive wording unless it is a name you would
   genuinely remember (a component, a library, an error code). Fuzzy is fine.
2. kind "detail" — one specific thing you remember that is NOT in the title, preferably from the
   comments or deep in the body (the root cause, the workaround, the decision, a config key, a
   fragment of an error message, who found what). Memory of exact strings is approximate: give a
   fragment or a paraphrase, not a long verbatim quote. One or two sentences.
3. kind "request" — how a teammate (a PM, support person, or another agent) would ask you to find
   it, in THEIR vocabulary: symptoms, user-facing effects, lay terms or synonyms rather than the
   ticket's jargon. One or two sentences, phrased as a request ("Can you find the ticket where ...").

Rules: never include the ticket key or number. Don't mention which project file it came from unless
a teammate naturally would (e.g. "the mobile app", "the payments service" is fine). Each recollection
should be something a reasonable person would say — not a riddle, not a transcript.

Output: a JSON array, one element per recollection:
  {"target": "<ticket key>", "kind": "gist|detail|request", "recollection": "..."}
