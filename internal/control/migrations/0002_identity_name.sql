-- A person's display name, from the ID token's name claim (T-130). Set at
-- sign-in when the claim is present and differs; NULL until then. It is
-- PII and stays here: it never enters a workspace's event log.
ALTER TABLE identities ADD COLUMN name TEXT;
