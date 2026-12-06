-- A version keeps the iat of the request token that last wrote its translations, its publication included. A
-- write of them signed no later than that is refused, so a request replayed, or signed before a newer one, never
-- brings older translations back. Null when no API key signed that write, as on a local stack whose publisher
-- check is open. A nullable column without a default changes the catalog alone.
ALTER TABLE plugin_versions
ADD COLUMN messages_issued_at timestamp(0) with time zone;
