-- Times are in milliseconds. titles, keywords and read are JSON; read is "all_users" or a list of ids of groups. name_key is
-- the name without its hyphens. revision rises with each change. An entry is never deleted.
CREATE TABLE brokkr_entry (id TEXT PRIMARY KEY, name TEXT NOT NULL, name_key TEXT NOT NULL, kind TEXT NOT NULL, owner TEXT NOT NULL,
  titles TEXT NOT NULL, keywords TEXT NOT NULL, read TEXT NOT NULL, upstream TEXT NOT NULL DEFAULT '', current INTEGER,
  revision INTEGER NOT NULL DEFAULT 1, tenant_id TEXT NOT NULL, created_by TEXT NOT NULL, created_at INTEGER NOT NULL,
  changed_at INTEGER NOT NULL, UNIQUE (tenant_id, name), UNIQUE (tenant_id, name_key)) STRICT;
CREATE INDEX brokkr_entry_owner ON brokkr_entry (tenant_id, owner, name);
