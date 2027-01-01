-- A version and its translations are stored by one statement, so the registry holds both or neither. Each
-- translation takes the key of the version stored with it. PostgreSQL checks the translations' foreign key when
-- the statement ends, so it finds the version although the parts of the WITH share one snapshot.
WITH
  version AS (
    INSERT INTO
      plugin_versions (
        plugin,
        major,
        minor,
        patch,
        prerelease,
        schema,
        exports,
        links,
        migration,
        ui,
        proof,
        api_key_id,
        published_at,
        messages_issued_at
      )
    VALUES
      (
        ?0,
        ?1,
        ?2,
        ?3,
        ?4,
        ?5::jsonb,
        ?6::jsonb,
        ?7::jsonb,
        ?8,
        ?9,
        ?10,
        ?11,
        ?12,
        ?13
      )
    RETURNING
      plugin,
      major,
      minor,
      patch,
      prerelease
  )
INSERT INTO
  plugin_messages (
    plugin,
    major,
    minor,
    patch,
    prerelease,
    language,
    title,
    description,
    messages
  )
SELECT
  version.plugin,
  version.major,
  version.minor,
  version.patch,
  version.prerelease,
  data.language,
  data.title,
  data.description,
  data.messages::jsonb
FROM
  version,
  unnest(
    ARRAY[?14]::text[],
    ARRAY[?15]::text[],
    ARRAY[?16]::text[],
    ARRAY[?17]::text[]
  ) AS data (language, title, description, messages);
