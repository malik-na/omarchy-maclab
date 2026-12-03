-- Token-independent recovery and enrolled-token tables for crash-atomic
-- reconciliation with reports.db. Pure table additions avoid mutating
-- lend_grants so any version-19 database upgrades cleanly.
CREATE TABLE IF NOT EXISTS lend_pending (
    device_id  TEXT PRIMARY KEY,
    token_hash TEXT NOT NULL,
    device_key TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    account_id INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS lend_enrolled (
    device_id  TEXT PRIMARY KEY,
    token_hash TEXT NOT NULL
);
