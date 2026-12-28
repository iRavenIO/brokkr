-- The accounts that the owner said yes to. Times are in milliseconds. A row counts while it has no end and confirmed_by is the
-- owner. brokkr_waiting holds the accounts that were refused and wait for the owner; told_at says when the alert was raised.
CREATE TABLE brokkr_confirmed (id TEXT PRIMARY KEY, user_id TEXT NOT NULL, confirmed_by TEXT NOT NULL, confirmed_at INTEGER NOT NULL,
  ended_at INTEGER, ended_why TEXT NOT NULL DEFAULT '', tenant_id TEXT NOT NULL) STRICT;
CREATE UNIQUE INDEX brokkr_confirmed_live ON brokkr_confirmed (tenant_id, user_id) WHERE ended_at IS NULL;
CREATE INDEX brokkr_confirmed_ended ON brokkr_confirmed (tenant_id, ended_at, id);
CREATE TABLE brokkr_waiting (tenant_id TEXT NOT NULL, user_id TEXT NOT NULL, asked_at INTEGER NOT NULL, told_at INTEGER,
  PRIMARY KEY (tenant_id, user_id)) STRICT;
CREATE TABLE brokkr_owner (tenant_id TEXT PRIMARY KEY, user_id TEXT NOT NULL, since INTEGER NOT NULL) STRICT;
-- The last change of a sign-in provider that Heimdall told of.
CREATE TABLE brokkr_provider_change (tenant_id TEXT PRIMARY KEY, changed_by TEXT NOT NULL, changed_at INTEGER NOT NULL) STRICT;
