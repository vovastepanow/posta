package posta

// Queue public media that lack neutral observations, irrespective of old labels.
const publicClassificationHasMediaSQL = `(coalesce(p.data->>'image','') <> ''
 OR coalesce(p.data->>'video','') <> ''
 OR coalesce(p.data->>'image_local','') <> ''
 OR coalesce(p.data->>'video_local','') <> ''
 OR (CASE WHEN jsonb_typeof(p.data->'images')='array'
 THEN jsonb_array_length(p.data->'images') ELSE 0 END) > 0
 OR (CASE WHEN jsonb_typeof(p.data->'gallery')='array'
 THEN jsonb_array_length(p.data->'gallery') ELSE 0 END) > 1)`
// Only the validated observation of the exact current revision can block it.
const publicMediaSafetySaveSQL = `UPDATE public_posts SET media_safety_review=$4::jsonb
 WHERE source_key=$1 AND post_key=$2
 AND posta_public_revision(data)=posta_public_revision($3::jsonb)
 AND media_safety_review = '[]'::jsonb`

const publicMediaNeedsObservationSQL = `(` + publicClassificationHasMediaSQL + `
 AND NOT EXISTS (SELECT 1 FROM public_post_media_observations m
 WHERE m.source_key=p.source_key AND m.post_key=p.post_key))`

// Open retrieval needs neutral media evidence, not topic assignments.
// Text is already indexed on ingestion; it requires no taxonomy model call.
const publicMediaClaimSQL = `UPDATE public_posts p SET classification_at=$3
 WHERE p.source_key=$1 AND p.post_key=$2 AND p.classification_at < $3-3600
 AND posta_public_revision(p.data)=posta_public_revision($4::jsonb)
 AND ` + publicEmbeddingSafeSQL + ` AND ` + publicMediaNeedsObservationSQL

const publicMediaBackfillSQL = `SELECT p.source_key,p.post_key,p.data FROM public_posts p
 WHERE p.last_seen >= $1 AND p.classification_at < $2 AND p.source_key=ANY($3::text[])
 AND ` + publicEmbeddingSafeSQL + ` AND ` + publicMediaNeedsObservationSQL + `
 ORDER BY p.classification_at ASC,p.last_seen DESC,p.source_key,p.post_key LIMIT 30`
