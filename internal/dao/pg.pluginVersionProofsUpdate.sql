-- Each version the request names takes its new proof and the ID of the key that signed it, and keeps everything
-- else. A proof vouches for the modules of its version, which never change, so a new proof of the same modules
-- vouches for the same version.
--
-- The request applies to every version it names or to none: the update matches nothing unless the registry holds
-- as many of them as the request names.
WITH
  data AS (
    SELECT
      *
    FROM
      unnest(
        ARRAY[?1]::text[],
        ARRAY[?2]::integer[],
        ARRAY[?3]::integer[],
        ARRAY[?4]::integer[],
        ARRAY[?5]::text[],
        ARRAY[?6]::text[]
      ) AS data (plugin, major, minor, patch, prerelease, proof)
  ),
  held AS (
    SELECT
      count(*) AS count
    FROM
      plugin_versions
      JOIN data USING (plugin, major, minor, patch, prerelease)
  )
UPDATE plugin_versions
SET
  proof = data.proof,
  api_key_id = ?0
FROM
  data,
  held
WHERE
  (
    plugin_versions.plugin,
    plugin_versions.major,
    plugin_versions.minor,
    plugin_versions.patch,
    plugin_versions.prerelease
  ) = (
    data.plugin,
    data.major,
    data.minor,
    data.patch,
    data.prerelease
  )
  AND held.count = (
    SELECT
      count(*)
    FROM
      data
  )
RETURNING
  plugin_versions.plugin,
  plugin_versions.major,
  plugin_versions.minor,
  plugin_versions.patch,
  plugin_versions.prerelease;
