-- Times are in milliseconds. A row is written once with the state offered. file_list is the text that the digest is made of.
-- facts, origin, accepted, by_key and hints are JSON.
CREATE TABLE brokkr_version (id TEXT PRIMARY KEY, entry_id TEXT NOT NULL, number INTEGER NOT NULL, digest TEXT NOT NULL, files INTEGER NOT NULL,
  bytes INTEGER NOT NULL, label TEXT NOT NULL, agent_description TEXT NOT NULL, file_list TEXT NOT NULL, facts TEXT NOT NULL, origin TEXT NOT NULL,
  state TEXT NOT NULL, publisher TEXT NOT NULL, offered_at INTEGER NOT NULL, checker TEXT, checked_at INTEGER, self_checked INTEGER NOT NULL DEFAULT 0,
  accepted TEXT NOT NULL DEFAULT '[]', called_back_by TEXT, called_back_at INTEGER, reason TEXT NOT NULL DEFAULT '', by_key TEXT, hints TEXT,
  tenant_id TEXT NOT NULL, UNIQUE (entry_id, number), UNIQUE (entry_id, digest)) STRICT;
CREATE INDEX brokkr_version_digest ON brokkr_version (tenant_id, digest);
