-- Each language of the request is stored whole, in place of the row the version held for it. A language the
-- request leaves out keeps its row. The proof of a version covers its modules alone, so it stays valid under new
-- translations, and the schema, the exports, the rules and the modules of the version stay as they were published.
-- The version keeps the iat of the write. A version the registry lacks updates nothing, and its translations break
-- their foreign key.
WITH
  version AS (
    UPDATE plugin_versions
    SET
      messages_issued_at = ?5
    WHERE
      plugin = ?0
      AND major = ?1
      AND minor = ?2
      AND patch = ?3
      AND prerelease = ?4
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
  ?0,
  ?1,
  ?2,
  ?3,
  ?4,
  data.language,
  data.title,
  data.description,
  data.messages::jsonb
FROM
  unnest(
    ARRAY[?6]::text[],
    ARRAY[?7]::text[],
    ARRAY[?8]::text[],
    ARRAY[?9]::text[]
  ) AS data (language, title, description, messages)
ON CONFLICT (plugin, major, minor, patch, prerelease, language) DO UPDATE
SET
  title = EXCLUDED.title,
  description = EXCLUDED.description,
  messages = EXCLUDED.messages;
