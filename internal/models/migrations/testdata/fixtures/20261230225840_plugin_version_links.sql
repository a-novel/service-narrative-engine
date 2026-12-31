-- A fixture runs after its matching migration and seeds data for the rollback. The version an earlier fixture
-- published gains a rule, so the down migration drops the column while a version holds one.
--
-- The checks fail the roundtrip unless that version declared no rule before, and its bytes count the rule.
DO $$
BEGIN
  UPDATE plugin_versions
  SET
    links = '{"order": {"rule": "sequence", "steps": {"select": "$.scenes[*]", "id": "/id", "target": "scenes"}}}'
  WHERE
    plugin = 'fixture-plugin'
    AND links = '{}';

  IF NOT FOUND THEN
    RAISE EXCEPTION 'a version published before the migration holds something else than an empty object';
  END IF;

  IF EXISTS (
    SELECT
      1
    FROM
      plugin_versions
    WHERE
      bytes <> octet_length(schema::text) + octet_length(exports::text) + octet_length(links::text) + octet_length(ui) + coalesce(octet_length(migration), 0)
  ) THEN
    RAISE EXCEPTION 'the bytes of a version leave its rules out';
  END IF;
END
$$;
