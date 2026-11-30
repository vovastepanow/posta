-- Shared prepaid packages. charged_bytes includes traffic already observed and
-- reservations for live connections; unused reservations are returned on close.
CREATE TABLE proxy_traffic_quotas (
    quota_key text PRIMARY KEY,
    limit_bytes bigint NOT NULL CHECK (limit_bytes >= 0),
    charged_bytes bigint NOT NULL DEFAULT 0 CHECK (charged_bytes >= 0)
);
ALTER TABLE proxies ADD COLUMN quota_key text REFERENCES proxy_traffic_quotas(quota_key);
CREATE INDEX proxies_quota_key ON proxies(quota_key) WHERE quota_key IS NOT NULL;
