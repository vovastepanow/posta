-- Preserve identifiers and encrypted URLs from the existing proxy registry.
-- Existing entries are scraper-only until the administrator assigns media.
ALTER TABLE proxies
    ADD COLUMN role text NOT NULL DEFAULT 'scraper' CHECK (role IN ('scraper','media','both')),
    ADD COLUMN priority integer NOT NULL DEFAULT 100 CHECK (priority BETWEEN 0 AND 10000),
    ADD COLUMN bytes_used bigint NOT NULL DEFAULT 0,
    ADD COLUMN requests_count bigint NOT NULL DEFAULT 0,
    ADD COLUMN errors_count bigint NOT NULL DEFAULT 0;
CREATE INDEX proxies_role_priority ON proxies(role,priority) WHERE enabled;
