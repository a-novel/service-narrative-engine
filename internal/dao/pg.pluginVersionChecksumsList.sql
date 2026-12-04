-- Versions published in the same second follow by their key, so the order is total. Nothing deletes a version,
-- so one published during a sweep can make the next page repeat a version, never skip one. The checksums are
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
  published_at,
  count(*) OVER () AS total
FROM
  plugin_versions
ORDER BY
  published_at,
  plugin,
  major,
  minor,
  patch,
  prerelease
LIMIT
  ?0
OFFSET
  ?1;
