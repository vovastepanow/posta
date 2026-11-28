-- Old warm counts were computed with the historical editorial policy.
-- Keep sources and jobs; do not treat their old post verdicts as ready supply.
UPDATE public_warm_profiles
SET checked_at=0, ready_count=0, duplicate_count=0,
    missing_media_count=0, diagnosis='not_checked';

-- Refresh healthy jobs without overriding real provider/rate-limit backoffs.
UPDATE source_autopilot_jobs j
SET next_run_at=LEAST(j.next_run_at, extract(epoch FROM clock_timestamp())::bigint)
WHERE j.scope='public' AND j.kind='auto_discovery' AND j.enabled
  AND j.demand_active AND j.last_error=''
  AND EXISTS (SELECT 1 FROM public_warm_profiles p WHERE p.topic_key=j.topic_key AND p.enabled);
