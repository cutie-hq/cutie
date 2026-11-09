-- A lease's window is renewed_at..expires_at: the last claim or heartbeat.
-- Backfill live leases from the log: a ticket's latest lease.acquired or
-- lease.renewed event (by seq, as replay sees it; ts is wall-clock and can
-- step back) is its current lease's (a lease ends in released or
-- expired, which deletes the row), so replay and projection agree.
ALTER TABLE leases ADD COLUMN renewed_at INTEGER NOT NULL DEFAULT 0;
UPDATE leases SET renewed_at = COALESCE(
    (SELECT ts FROM events
      WHERE events.ticket = leases.n AND events.type IN ('lease.acquired', 'lease.renewed')
      ORDER BY seq DESC LIMIT 1),
    acquired_at);
