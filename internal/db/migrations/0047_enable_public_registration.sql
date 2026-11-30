-- Public launch: remove the previous private-site registration lock once.
-- Administrators may still close registration later without an override at startup.
INSERT INTO kv(key, value, expires_at) VALUES ('admin:tunables', '{"registration":true}'::jsonb, 0)
ON CONFLICT(key) DO UPDATE SET value = kv.value || '{"registration":true}'::jsonb, expires_at = 0, updated_at = now();
