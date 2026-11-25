-- A ticket's reporter (T-128): the actor of its ticket.created event. No
-- event carries it as a field; replay reads it off that event, so the
-- backfill does the same.
ALTER TABLE tickets ADD COLUMN reporter TEXT NOT NULL DEFAULT '';
UPDATE tickets SET reporter = coalesce(
    (SELECT e.actor FROM events e WHERE e.type = 'ticket.created' AND e.ticket = tickets.n ORDER BY e.seq DESC LIMIT 1), '');
