-- Dropping the column loses the order of the writes of each version's translations: the next signed write of a
-- version passes, whatever its iat.
ALTER TABLE plugin_versions
DROP COLUMN IF EXISTS messages_issued_at;
