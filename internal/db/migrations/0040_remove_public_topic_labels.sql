-- Preserve historical safety findings before removing obsolete global labels.
CREATE OR REPLACE FUNCTION posta_invalidate_unsafe_public_media() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.media_safety_review <> '[]'::jsonb AND NEW.media_safety_review IS DISTINCT FROM OLD.media_safety_review THEN
  DELETE FROM public_post_media_observations WHERE source_key=NEW.source_key AND post_key=NEW.post_key;
  DELETE FROM public_post_embeddings WHERE source_key=NEW.source_key AND post_key=NEW.post_key;
 END IF;
 RETURN NEW;
END;
$$;

UPDATE public_posts p SET media_safety_review = (
 SELECT jsonb_agg(DISTINCT flag) FROM (
  SELECT jsonb_array_elements_text(p.media_safety_review) AS flag
  UNION ALL
  SELECT CASE WHEN t.topic_key='adult.lewd_humor' THEN 'lewd_humor'
              WHEN t.topic_key='shock' OR t.topic_key LIKE 'shock.%' THEN 'shock'
              ELSE 'adult' END
  FROM public_post_topics t WHERE t.source_key=p.source_key AND t.post_key=p.post_key
   AND (t.topic_key='adult' OR t.topic_key LIKE 'adult.%' OR t.topic_key='shock' OR t.topic_key LIKE 'shock.%')
 ) flags
)
WHERE EXISTS (SELECT 1 FROM public_post_topics t WHERE t.source_key=p.source_key AND t.post_key=p.post_key
 AND (t.topic_key='adult' OR t.topic_key LIKE 'adult.%' OR t.topic_key='shock' OR t.topic_key LIKE 'shock.%'));

CREATE OR REPLACE FUNCTION posta_invalidate_public_topics() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
 IF posta_public_revision(OLD.data) IS DISTINCT FROM posta_public_revision(NEW.data) THEN
  NEW.classification_at := 0;
 END IF;
 RETURN NEW;
END;
$$;
DROP TABLE public_post_topics;
