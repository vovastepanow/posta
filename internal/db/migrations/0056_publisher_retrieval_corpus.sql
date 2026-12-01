-- Public-feed observations are discovery data, never source approvals.
-- Posts live once in public_posts; this index only retains their identities.
CREATE TABLE publisher_retrieval_sources (
 source_key text PRIMARY KEY,
 title text NOT NULL,
 post_keys text[] NOT NULL CHECK(cardinality(post_keys)<=20),
 observed_at bigint NOT NULL,
 http_status integer NOT NULL
);
CREATE INDEX publisher_retrieval_observed ON publisher_retrieval_sources(observed_at DESC);

-- Bootstrap from already fetched public observations, without network or AI.
INSERT INTO publisher_retrieval_sources(source_key,title,post_keys,observed_at,http_status)
 SELECT source_key,min(coalesce(data->>'source','')),
 (array_agg(post_key ORDER BY last_seen DESC,post_key))[1:20],max(last_seen),200
 FROM public_posts WHERE last_seen>=extract(epoch FROM now())::bigint-86400
 GROUP BY source_key;
