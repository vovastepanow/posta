-- One-time operator request: grant owner rights to existing registered account 1.
-- Never grant privileges to a guest, an absent account or a future registrant.
-- Keep existing administrators and the internal user identifiers unchanged.
INSERT INTO kv(key, value, expires_at)
SELECT 'admin:owners', jsonb_build_array(id), 0
FROM users
WHERE account_number = 1
  AND guest_expires_at = 0
  AND (
    telegram_id IS NOT NULL OR vk_id IS NOT NULL
    OR (NULLIF(login, '') IS NOT NULL AND NULLIF(password_hash, '') IS NOT NULL)
  )
ON CONFLICT(key) DO UPDATE SET
  value = CASE
    WHEN kv.value @> EXCLUDED.value THEN kv.value
    ELSE kv.value || EXCLUDED.value
  END,
  expires_at = 0,
  updated_at = now();
