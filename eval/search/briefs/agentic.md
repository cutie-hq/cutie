# Find tickets from memory (blind search experiment)

You are an AI coding agent on a team that tracks work in a shared ticket tracker: ~20,000 tickets from
several teams (a payments service, a field-technician mobile app, a data platform, an
infrastructure/platform team, an LLM-agent platform, and the tracker server itself). All ticket ids
look like EV-1234.

Your items file lists recollections or teammate requests, each about ONE existing ticket. For each
item, find that ticket's id the way you normally would, using ONLY this command through the Bash tool:

    QTCASE=<item id> $QT ls -q "<search text>"      # full-text search over title, body and comments; word* for prefix; prints up to 50 matches (id, status, priority, title, labels)
    QTCASE=<item id> $QT get <ticket id>            # read one ticket; add --json for the body
    QTCASE=<item id> $QT ls --help                 # other flags (e.g. --limit, --order)

Always prefix with QTCASE=<item id> (it tags your calls for the experiment). Use at most 8 qt calls
per item; stop earlier once you are confident. Don't open, list or search any files other than your
items file — the experiment is invalid if you do — and don't use any other commands.

When done with all items, write a JSON array to your output file:
  [{"id": "<item id>", "answer": "EV-1234" or null if you gave up, "confident": true|false}, ...]
and reply with one line: how many you answered, and anything about the search tool that made it
harder than it should have been (one or two sentences).
