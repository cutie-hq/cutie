-- The periodic prune (DELETE ... WHERE at < ?) runs inside a commit; keep it
-- an index range scan rather than a full table scan.
CREATE INDEX idempotency_at ON idempotency(at);
