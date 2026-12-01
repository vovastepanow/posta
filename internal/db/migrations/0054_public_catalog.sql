-- A publication can describe many subjects/formats without belonging to one
-- branch of a taxonomy. These are retrieval hints, never editorial verdicts.
CREATE TABLE public_post_facets (
 source_key text NOT NULL,
 post_key text NOT NULL,
 facets jsonb NOT NULL CHECK (jsonb_typeof(facets)='array'),
 indexed_at bigint NOT NULL,
 model text NOT NULL,
 PRIMARY KEY(source_key,post_key),
 FOREIGN KEY(source_key,post_key) REFERENCES public_posts ON DELETE CASCADE
);
CREATE FUNCTION posta_public_facet_vector(doc jsonb) RETURNS tsvector
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
 SELECT to_tsvector('pg_catalog.simple',body)
     || to_tsvector('pg_catalog.russian',body)
     || to_tsvector('pg_catalog.english',body)
 FROM (SELECT coalesce(string_agg(f->>'label',' '),'') AS body
       FROM jsonb_array_elements(doc) f) t
$$;
CREATE INDEX public_post_facets_search ON public_post_facets USING gin(posta_public_facet_vector(facets));
CREATE FUNCTION posta_invalidate_public_facets() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
 IF posta_public_revision(OLD.data) IS DISTINCT FROM posta_public_revision(NEW.data)
    OR OLD.media_observation_revision IS DISTINCT FROM NEW.media_observation_revision THEN
  DELETE FROM public_post_facets WHERE source_key=OLD.source_key AND post_key=OLD.post_key;
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER public_facets_revision_changed BEFORE UPDATE OF data,media_observation_revision
 ON public_posts FOR EACH ROW EXECUTE FUNCTION posta_invalidate_public_facets();
ALTER TABLE public_posts ADD COLUMN last_accessed bigint NOT NULL DEFAULT 0;
CREATE INDEX public_posts_access ON public_posts(last_accessed,last_seen);

-- Bound the logical shared catalog independently of personal pools/history.
-- The single ledger row serializes quota reservations across workers.
CREATE TABLE public_catalog_capacity (
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton),
 posts bigint NOT NULL,
 data_bytes bigint NOT NULL,
 max_posts bigint NOT NULL DEFAULT 100000 CHECK(max_posts>0),
 max_data_bytes bigint NOT NULL DEFAULT 1073741824 CHECK(max_data_bytes>0)
);
INSERT INTO public_catalog_capacity(singleton,posts,data_bytes)
 SELECT true,count(*),coalesce(sum(octet_length(data::text)),0) FROM public_posts;
-- Take the quota lock before individual post rows, including UPDATE/DELETE.
-- This keeps upserts and garbage collection in the same lock order.
CREATE FUNCTION posta_lock_public_catalog_capacity() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
 PERFORM 1 FROM public_catalog_capacity WHERE singleton FOR UPDATE;
 RETURN NULL;
END;
$$;
CREATE TRIGGER public_catalog_write_serialization BEFORE INSERT OR UPDATE OF data OR DELETE
 ON public_posts FOR EACH STATEMENT EXECUTE FUNCTION posta_lock_public_catalog_capacity();
CREATE FUNCTION posta_public_catalog_capacity() RETURNS trigger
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
  -- Keep the previous observation when full; do not break source collection.
  RETURN NULL;
 END IF;
 IF TG_OP='DELETE' THEN RETURN OLD; END IF;
 RETURN NEW;
END;
$$;
-- AFTER INSERT avoids double accounting with INSERT ON CONFLICT UPDATE.
-- Admission is enforced before new inserts; updates/deletes adjust the ledger.
CREATE FUNCTION posta_public_catalog_insert_capacity() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
 PERFORM 1 FROM public_catalog_capacity WHERE singleton FOR UPDATE;
 IF NOT EXISTS(SELECT 1 FROM public_posts WHERE source_key=NEW.source_key AND post_key=NEW.post_key)
 AND EXISTS(SELECT 1 FROM public_catalog_capacity WHERE singleton AND
   (posts>=max_posts OR data_bytes+octet_length(NEW.data::text)>max_data_bytes)) THEN
  RETURN NULL;
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER public_catalog_insert_admission BEFORE INSERT ON public_posts
 FOR EACH ROW EXECUTE FUNCTION posta_public_catalog_insert_capacity();
CREATE TRIGGER public_catalog_insert_ledger AFTER INSERT ON public_posts
 FOR EACH ROW EXECUTE FUNCTION posta_public_catalog_capacity();
CREATE TRIGGER public_catalog_change_ledger BEFORE UPDATE OF data OR DELETE ON public_posts
 FOR EACH ROW EXECUTE FUNCTION posta_public_catalog_capacity();

ALTER TABLE public_warm_profiles ADD COLUMN origin text NOT NULL DEFAULT 'starter';
ALTER TABLE public_warm_profiles ADD COLUMN demand_users integer NOT NULL DEFAULT 0;
ALTER TABLE public_warm_profiles ADD COLUMN last_demand_at bigint NOT NULL DEFAULT 0;
