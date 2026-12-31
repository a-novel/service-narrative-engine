-- A version stores the rules its manifest declares, which derive the dynamic links of an instance from its
-- content. A version that declares none holds an empty object, as one without exports does, so a read has one
-- shape to serve. The versions already published declare none. A constant default changes the catalog alone.
ALTER TABLE plugin_versions
/* The rules that derive dynamic links from the content of an instance, by relationship. */
ADD COLUMN links jsonb NOT NULL DEFAULT '{}';

-- The bytes of a version count its rules as they count its other JSON documents. The new expression rewrites every
-- row under a lock that also blocks reads. Only the release job publishes, a row per plugin release, so the
-- registry stays small enough for a plain statement.
ALTER TABLE plugin_versions
ALTER COLUMN bytes
SET
  EXPRESSION AS (
    octet_length(schema::text) + octet_length(exports::text) + octet_length(links::text) + octet_length(ui) + coalesce(octet_length(migration), 0)
  );
