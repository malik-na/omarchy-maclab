-- Immutable enrollment receipts written inside the reports.db SignInLend
-- transaction so labd crash reconciliation never relies on mutable handle
-- state. Carries only opaque keys (device_id, device_key) and no Mac name or
-- person data.
CREATE TABLE lend_receipts (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  device_id TEXT NOT NULL,
  device_key TEXT NOT NULL CHECK (device_key GLOB 'd[0-9a-f]*' AND length(device_key) = 25),
  committed_at INTEGER NOT NULL CHECK (committed_at BETWEEN 1000000000000000 AND 99999999999999999)
) STRICT;
CREATE UNIQUE INDEX lend_receipts_device_id ON lend_receipts (device_id);
