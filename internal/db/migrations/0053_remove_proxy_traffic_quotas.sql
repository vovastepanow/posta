-- Remove the short-lived automatic quota feature. Retain all proxy rows,
-- credentials, counters, settings and the previous migration for upgrades.
ALTER TABLE proxies DROP COLUMN IF EXISTS quota_key;
DROP TABLE IF EXISTS proxy_traffic_quotas;
