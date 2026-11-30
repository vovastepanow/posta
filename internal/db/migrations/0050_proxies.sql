CREATE TABLE proxies (
    id text PRIMARY KEY,
    name text NOT NULL,
    url_enc text NOT NULL,
    endpoint text NOT NULL,
    fingerprint text NOT NULL UNIQUE,
    enabled boolean NOT NULL DEFAULT true,
    platforms text[] NOT NULL CHECK (cardinality(platforms) > 0),
    status text NOT NULL DEFAULT 'unchecked',
    last_error text NOT NULL DEFAULT '',
    last_checked_at bigint NOT NULL DEFAULT 0,
    latency_ms bigint NOT NULL DEFAULT 0,
    external_ip text NOT NULL DEFAULT '',
    country text NOT NULL DEFAULT '',
    created_at bigint NOT NULL DEFAULT extract(epoch FROM now())::bigint
);
CREATE INDEX proxies_enabled ON proxies(enabled) WHERE enabled;
