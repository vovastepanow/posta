-- A full catalog must never keep advertising a stale, previously safe revision
-- after observing an edit it cannot store. Retain the identity, invalidate the
-- content, and let a later poll repair it after capacity has been reclaimed.
CREATE OR REPLACE FUNCTION posta_public_catalog_capacity() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE delta_posts bigint := 0; delta_bytes bigint := 0;
BEGIN
 IF TG_OP='INSERT' THEN
  delta_posts := 1; delta_bytes := octet_length(NEW.data::text);
 ELSIF TG_OP='DELETE' THEN
  delta_posts := -1; delta_bytes := -octet_length(OLD.data::text);
 ELSE
  delta_bytes := octet_length(NEW.data::text)-octet_length(OLD.data::text);
 END IF;
 UPDATE public_catalog_capacity SET posts=posts+delta_posts,data_bytes=data_bytes+delta_bytes
 WHERE singleton AND (delta_posts<=0 OR posts+delta_posts<=max_posts)
 AND (delta_bytes<=0 OR data_bytes+delta_bytes<=max_data_bytes);
 IF NOT FOUND THEN
  IF TG_OP='UPDATE' THEN
   NEW.data := '{"text_incomplete":true}'::jsonb;
   IF octet_length(NEW.data::text)>octet_length(OLD.data::text) THEN
    NEW.data := '{}'::jsonb;
   END IF;
   UPDATE public_catalog_capacity
    SET data_bytes=data_bytes+octet_length(NEW.data::text)-octet_length(OLD.data::text)
    WHERE singleton;
   RETURN NEW;
  END IF;
  RETURN NULL;
 END IF;
 IF TG_OP='DELETE' THEN RETURN OLD; END IF;
 RETURN NEW;
END;
$$;
