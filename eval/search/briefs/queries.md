# Searching a ticket tracker from memory

You are an AI coding agent on a team that tracks its work in a shared ticket tracker. The workspace
holds about 20,000 tickets from several teams (a payments service, a field-technician mobile app, a
data platform, an infrastructure/platform team, an LLM-agent platform, and the tracker server
itself). You find tickets with this tool (description verbatim, as you would see it):

    query_tickets — "Filter tickets. All clauses are ANDed; label "key:*" matches any value."
      text: "full-text search over title, body and comments; word* for prefix; over 10,000 matches is too_broad"
      limit: "default 50, max 500"
      order: "n (oldest first, default), -n, or priority"
    Results come back as a page of short summaries: id, title, status, priority, labels.

Below are items, each a recollection or a request from a teammate about ONE existing ticket. For each
item, write the `text` value you would actually send to find that ticket:

- q1: your first search.
- q2: what you would try next if the ticket was not in what q1 returned.
- q3: a third, different attempt if q2 also failed.

You will not see results; write what you would plausibly try. Use only the text parameter (no labels,
status or other filters). Do not explain.

Output a JSON array: [{"id": "<item id>", "queries": ["q1", "q2", "q3"]}, ...] — one element per item,
in any order.
