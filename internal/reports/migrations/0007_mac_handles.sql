-- Mac handles: every lab Mac's GitHub handle, shown to everyone beside its
-- reports. A Mac is one device under an opaque device key (never its name)
-- with each Machine key it has had, so a reinstalled Mac stays one Mac. The
-- handle is pinned to the account id and kept as the account's handle now;
-- a row with neither has no handle. signed_in is whether the device's latest
-- Machine key is signed in as that account, on_team whether the account is
-- on the Omarchy M team, retired whether the Mac was Retired, and standalone
-- whether the lab knows the Mac only by a Mac sign-in, not as one it
-- enrolled. A Machine key's used_at is when it was last tied to its Mac,
-- signed a report or signed in: the Mac's current key is the one used last.
CREATE TABLE mac_handles (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  device_key TEXT NOT NULL CHECK (device_key GLOB 'd[0-9a-f]*' AND length(device_key) = 25),
  account_id INTEGER,
  handle TEXT,
  signed_in INTEGER NOT NULL DEFAULT 0 CHECK (signed_in IN (0, 1)),
  on_team INTEGER NOT NULL DEFAULT 0 CHECK (on_team IN (0, 1)),
  retired INTEGER NOT NULL DEFAULT 0 CHECK (retired IN (0, 1)),
  standalone INTEGER NOT NULL DEFAULT 0 CHECK (standalone IN (0, 1)),
  updated_at INTEGER NOT NULL CHECK (updated_at BETWEEN 1000000000000000 AND 99999999999999999),
  CHECK ((account_id IS NULL) = (handle IS NULL)),
  CHECK (signed_in = 0 OR account_id IS NOT NULL)
) STRICT;
CREATE UNIQUE INDEX mac_handles_device_key ON mac_handles (device_key);
CREATE INDEX mac_handles_account_id ON mac_handles (account_id);

CREATE TABLE mac_handle_keys (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  machine_id TEXT NOT NULL,
  device_key TEXT NOT NULL,
  created_at INTEGER NOT NULL CHECK (created_at BETWEEN 1000000000000000 AND 99999999999999999),
  used_at INTEGER NOT NULL CHECK (used_at BETWEEN 1000000000000000 AND 99999999999999999)
) STRICT;
CREATE UNIQUE INDEX mac_handle_keys_machine_id ON mac_handle_keys (machine_id);
CREATE INDEX mac_handle_keys_device_key ON mac_handle_keys (device_key);
