package gatewaystore

// migrations run in order, each in its own transaction. A released step never
// changes: a new version adds one at the end.
var migrations = []string{
	`
CREATE TABLE installation (
  only_row    INTEGER PRIMARY KEY CHECK (only_row = 1),
  gateway_id  TEXT NOT NULL,
  label       TEXT NOT NULL,
  created_at  INTEGER NOT NULL,
  -- The newest time ever seen. A clock that jumps back revives nothing.
  latest_at   INTEGER NOT NULL
) STRICT;

CREATE TABLE admins (
  id            TEXT PRIMARY KEY,
  password_hash TEXT NOT NULL,
  created_at    INTEGER NOT NULL,
  changed_at    INTEGER NOT NULL
) STRICT;

CREATE TABLE one_time_codes (
  purpose    TEXT PRIMARY KEY CHECK (purpose IN ('setup', 'recovery')),
  hash       BLOB NOT NULL,
  expires_at INTEGER NOT NULL,
  tries_left INTEGER NOT NULL CHECK (tries_left >= 0)
) STRICT;

CREATE TABLE admin_sessions (
  token_hash   BLOB PRIMARY KEY,
  csrf_hash    BLOB NOT NULL,
  admin_id     TEXT NOT NULL REFERENCES admins (id) ON DELETE CASCADE,
  role         TEXT NOT NULL,
  -- Stays the same when the password is given again within one sign-in.
  login        TEXT NOT NULL,
  created_at   INTEGER NOT NULL,
  seen_at      INTEGER NOT NULL,
  expires_at   INTEGER NOT NULL,
  confirmed_at INTEGER NOT NULL
) STRICT, WITHOUT ROWID;

CREATE TABLE profiles (
  id   TEXT PRIMARY KEY,
  name TEXT NOT NULL
) STRICT;

CREATE TABLE device_groups (
  id         TEXT PRIMARY KEY,
  name       TEXT NOT NULL,
  created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE device_bindings (
  id            TEXT PRIMARY KEY,
  name          TEXT NOT NULL,
  group_id      TEXT NOT NULL REFERENCES device_groups (id) ON DELETE RESTRICT,
  status        TEXT NOT NULL CHECK (status IN ('invited', 'pending', 'active', 'revoked', 'expired')),
  public_key    TEXT,
  address_index INTEGER NOT NULL,
  created_at    INTEGER NOT NULL,
  expires_at    INTEGER,
  active_at     INTEGER,
  ended_at      INTEGER,
  CHECK (status NOT IN ('pending', 'active') OR public_key IS NOT NULL),
  CHECK (status NOT IN ('invited', 'pending') OR expires_at IS NOT NULL)
) STRICT;
-- An address belongs to one device at a time, a key to one device for ever.
CREATE UNIQUE INDEX device_address ON device_bindings (address_index) WHERE status IN ('invited', 'pending', 'active');
CREATE UNIQUE INDEX device_key ON device_bindings (public_key) WHERE public_key IS NOT NULL;
CREATE INDEX device_group ON device_bindings (group_id);

CREATE TABLE retired_keys (
  public_key TEXT PRIMARY KEY,
  retired_at INTEGER NOT NULL
) STRICT, WITHOUT ROWID;

CREATE TABLE policy_revisions (
  revision   INTEGER PRIMARY KEY,
  parent     INTEGER,
  policy     TEXT NOT NULL CHECK (json_valid(policy)),
  state      TEXT NOT NULL CHECK (state IN ('active', 'replaced', 'rolled-back')),
  created_at INTEGER NOT NULL
) STRICT;
CREATE UNIQUE INDEX one_active_policy ON policy_revisions (state) WHERE state = 'active';

CREATE TABLE operations (
  id            TEXT PRIMARY KEY,
  kind          TEXT NOT NULL,
  login         TEXT NOT NULL,
  base_revision INTEGER NOT NULL,
  policy        TEXT NOT NULL CHECK (json_valid(policy)),
  preview       TEXT NOT NULL CHECK (json_valid(preview)),
  names         TEXT NOT NULL CHECK (json_valid(names)),
  stage         TEXT NOT NULL CHECK (stage IN ('previewed', 'applying', 'waiting', 'confirmed', 'rolled-back', 'failed')),
  reason        TEXT NOT NULL DEFAULT '',
  created_at    INTEGER NOT NULL,
  expires_at    INTEGER NOT NULL,
  applied_at    INTEGER,
  settled_at    INTEGER
) STRICT;
CREATE UNIQUE INDEX one_running_operation ON operations ((1)) WHERE stage IN ('applying', 'waiting');

CREATE TABLE idempotency (
  key        TEXT PRIMARY KEY,
  request    BLOB NOT NULL,
  status     INTEGER,
  response   BLOB,
  created_at INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX idempotency_age ON idempotency (created_at);

CREATE TABLE settings (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
) STRICT, WITHOUT ROWID;

CREATE TABLE audit_events (
  id       INTEGER PRIMARY KEY AUTOINCREMENT,
  at       INTEGER NOT NULL,
  type     TEXT NOT NULL,
  role     TEXT NOT NULL,
  result   TEXT NOT NULL,
  revision INTEGER
) STRICT;
CREATE INDEX audit_age ON audit_events (at);
`,
	// A guest has an end from the beginning. Everybody else has none.
	"ALTER TABLE device_bindings ADD COLUMN access_ends_at INTEGER;",
	// A device changes its key with an invitation that takes the place of its
	// line once it is used.
	`
ALTER TABLE device_bindings ADD COLUMN replaces TEXT;
CREATE UNIQUE INDEX device_replacement ON device_bindings (replaces) WHERE replaces IS NOT NULL AND status IN ('invited', 'pending');
`,
}
