-- Tokens no longer record the token they were minted with (T-169): only an
-- OIDC session or the server's qt admin mints by default, so lineage and
-- its revoke cascade are gone. Tokens minted with a token before this keep
-- working but no longer die with it; an admin lists and revokes them in
-- Settings -> Agent tokens or with qt admin token ls|rm.
ALTER TABLE tokens DROP COLUMN parent;
