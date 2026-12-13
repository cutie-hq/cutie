-- Device grants by expiry (T-208): every sign-in start prunes by
-- expires_at, the MaxDeviceGrants cap sweeps by it, and count(*) walks this
-- small index. Without it a refused start at the cap scanned the table
-- twice under the write lock (~17 ms at 100,000 rows), starving every other
-- system.db write.
CREATE INDEX device_grants_expires ON device_grants(expires_at);
