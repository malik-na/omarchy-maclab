-- Persisted `lab lend` grants bound 1:1 to Volunteer enrollment tokens so
-- Machine-key proof and replacement consent survive labd restarts.
CREATE TABLE lend_grants (
  token_hash      TEXT PRIMARY KEY,
  challenge       TEXT NOT NULL,
  pub_key         TEXT NOT NULL,
  machine_id      TEXT NOT NULL,
  account_id      INTEGER NOT NULL,
  handle          TEXT NOT NULL,
  replace_signin  INTEGER NOT NULL DEFAULT 0,
  was_account_id  INTEGER NOT NULL DEFAULT 0,
  was_handle      TEXT NOT NULL DEFAULT '',
  was_signed_at   INTEGER NOT NULL DEFAULT 0,
  expires         INTEGER NOT NULL
);
