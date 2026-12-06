-- The lock holds until the transaction ends, so the writes of a version's translations run one at a time, and each
-- reads the iat the one before it stored. It is the lock the write of the iat takes, which leaves the foreign keys
-- of the version free.
SELECT
  messages_issued_at
FROM
  plugin_versions
WHERE
  plugin = ?0
  AND major = ?1
  AND minor = ?2
  AND patch = ?3
  AND prerelease = ?4
FOR NO KEY UPDATE;
