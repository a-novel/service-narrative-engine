-- A version the registry lacks returns no row, so the caller finds it by the row it misses. The checksums are
-- stored, so the read loads no module.
SELECT
  plugin,
  major,
  minor,
  patch,
  prerelease,
  encode(ui_checksum, 'hex') AS ui_checksum,
  encode(migration_checksum, 'hex') AS migration_checksum,
  api_key_id,
  published_at
FROM
  plugin_versions
WHERE
  (plugin, major, minor, patch, prerelease) IN (
    SELECT
      *
    FROM
      unnest(
        ARRAY[?0]::text[],
        ARRAY[?1]::integer[],
        ARRAY[?2]::integer[],
        ARRAY[?3]::integer[],
        ARRAY[?4]::text[]
      )
  )
LIMIT
  ?5;
