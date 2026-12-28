-- Which changes of an entry were stored, so that a change that is sent twice is found again below a newer one. A row is needed
-- only while the change may be sent again, and is removed later. at is in milliseconds.
CREATE TABLE brokkr_entry_change (id TEXT PRIMARY KEY, entry_id TEXT NOT NULL, at INTEGER NOT NULL, tenant_id TEXT NOT NULL) STRICT;
CREATE INDEX brokkr_entry_change_at ON brokkr_entry_change (tenant_id, at);
