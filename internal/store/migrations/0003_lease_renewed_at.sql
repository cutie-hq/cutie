-- A lease's window is renewed_at..expires_at: the last claim or heartbeat.
ALTER TABLE leases ADD COLUMN renewed_at INTEGER NOT NULL DEFAULT 0;
