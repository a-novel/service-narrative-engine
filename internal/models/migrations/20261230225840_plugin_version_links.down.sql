-- The rules of every published version are lost, and no later migration brings them back.
--
-- The bytes of a version stop counting its rules first: the expression names the column, which could not go
-- otherwise.
ALTER TABLE plugin_versions
ALTER COLUMN bytes
SET
  EXPRESSION AS (
    octet_length(schema::text) + octet_length(exports::text) + octet_length(ui) + coalesce(octet_length(migration), 0)
  );

ALTER TABLE plugin_versions
DROP COLUMN IF EXISTS links;
