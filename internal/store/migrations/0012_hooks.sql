-- Outbound webhooks (T-101). hooks is the projection of hook.created /
-- hook.updated / hook.deleted: dest is the URL's origin and url_sha256 its
-- fingerprint, filter the watch filter as JSON. The other two tables are
-- not projections of events, and `qt admin verify` never compares them:
-- hook_secrets holds the full URL (a webhook URL can carry a credential)
-- and the signing secret; hook_status the deliverer's cursor (seq and the
-- timestamp of its event, ns) and failing state, written without events.
CREATE TABLE IF NOT EXISTS hooks (
    id         TEXT    PRIMARY KEY,
    dest       TEXT    NOT NULL,
    url_sha256 TEXT    NOT NULL,
    filter     TEXT    NOT NULL,
    enabled    INTEGER NOT NULL,
    created_by TEXT    NOT NULL,
    created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS hook_secrets (
    id     TEXT PRIMARY KEY,
    url    TEXT NOT NULL,
    secret TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS hook_status (
    id            TEXT    PRIMARY KEY,
    cursor        INTEGER NOT NULL,
    cursor_ts     INTEGER NOT NULL,
    failing_since INTEGER NOT NULL DEFAULT 0,
    last_error    TEXT    NOT NULL DEFAULT ''
);
