-- Bind independently assessed content to the original public observation.
-- Ignore only local cache details, counters and retrieval metadata.
CREATE FUNCTION posta_autopilot_input_revision(value jsonb) RETURNS text
LANGUAGE sql IMMUTABLE STRICT AS $$
 SELECT encode(sha256(convert_to((posta_public_revision(value)
  - ARRAY['source_key','image_local','video_local','phash','repeat_file_hashes',
          '_query_rank_for','_query_rank_score','_inventory_rank_for','_inventory_rank']::text[])::text,'UTF8')),'hex')
$$;

ALTER TABLE source_autopilot_content_results ADD COLUMN input_revision text NOT NULL DEFAULT '';
ALTER TABLE source_autopilot_post_evidence ADD COLUMN input_revision text NOT NULL DEFAULT '';

-- Version 10 requires complete album evidence and revision-bound verdicts.
UPDATE public_warm_profiles
SET checked_at=0, ready_count=0, duplicate_count=0,
    missing_media_count=0, diagnosis='not_checked';

UPDATE source_autopilot_jobs j
SET next_run_at=LEAST(j.next_run_at, extract(epoch FROM clock_timestamp())::bigint)
WHERE j.scope='public' AND j.kind='auto_discovery' AND j.enabled
  AND j.demand_active AND j.last_error='';
