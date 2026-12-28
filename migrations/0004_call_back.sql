-- called_back is the highest number that was the current version when it was called back. A check makes only a newer one current.
ALTER TABLE brokkr_entry ADD COLUMN called_back INTEGER;
CREATE INDEX brokkr_version_blocked ON brokkr_version (tenant_id, digest) WHERE state = 'blocked';
