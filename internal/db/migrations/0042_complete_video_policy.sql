-- Version 9 requires complete video evidence (including audio when present).
-- Retain historical data for diagnostics, but do not advertise old verdicts
-- as ready inventory. Stable literal intent keys and user settings remain.
UPDATE public_warm_profiles
SET checked_at=0, ready_count=0, duplicate_count=0,
    missing_media_count=0, diagnosis='not_checked';

UPDATE source_autopilot_jobs j
SET next_run_at=LEAST(j.next_run_at, extract(epoch FROM clock_timestamp())::bigint)
WHERE j.scope='public' AND j.kind='auto_discovery' AND j.enabled
  AND j.demand_active AND j.last_error='';
