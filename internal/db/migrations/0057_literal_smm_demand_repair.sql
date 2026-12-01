-- 0037 moved the old SMM key wholesale. Some installations actually stored
-- the literal title "smm" under that key. Such jobs fail the identity check on
-- every claim. Correct only the rows whose title proves that exact case.
DO $$
DECLARE
 literal_key text := 'v7:' || encode(sha256(convert_to('smm','UTF8')),'hex');
 broad_key text := 'v7:' || encode(sha256(convert_to('smm и блогинг','UTF8')),'hex');
BEGIN
 -- A subsequent explicit subscription (including an opt-out) takes priority.
 WITH moved AS (
   DELETE FROM source_autopilot_demands
   WHERE topic_key=broad_key AND lower(trim(topic))='smm'
   RETURNING user_id,topic,mode,posts_per_day,horizon_days,updated_at,paused
 )
 INSERT INTO source_autopilot_demands(user_id,topic_key,topic,mode,posts_per_day,horizon_days,updated_at,paused)
 SELECT user_id,literal_key,topic,mode,posts_per_day,horizon_days,updated_at,paused FROM moved
 ON CONFLICT(user_id,topic_key) DO NOTHING;

 -- Keep the historical evidence, overrides and checkpoints with their key.
 -- The scheduler will create/reuse the literal job from its corrected demand.
 UPDATE source_autopilot_jobs j SET topic='SMM и блогинг',
   demand_active=false,lease_token='',lease_until=0,generation=generation+1,
   last_error=CASE WHEN last_error='invalid public topic job' THEN '' ELSE last_error END
 WHERE j.topic_key=broad_key AND lower(trim(j.topic))='smm'
 AND j.kind IN ('auto_discovery','shadow_discovery');
END $$;
