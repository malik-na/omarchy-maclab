-- Forward-safe creation of lend_enrolled for any database already migrated to
-- version 20 before lend_enrolled was introduced.
CREATE TABLE IF NOT EXISTS lend_enrolled (
    device_id  TEXT PRIMARY KEY,
    token_hash TEXT NOT NULL
);
