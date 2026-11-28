-- A fixed UTF-8 conversion yields the same digest as the Go post identity.
-- PostgreSQL marks convert_to STABLE; the wrapper fixes the encoding and
-- makes this specific digest suitable for an expression index.
CREATE FUNCTION posta_public_post_hash(value text) RETURNS text
LANGUAGE plpgsql IMMUTABLE STRICT PARALLEL SAFE AS $$
BEGIN
 RETURN encode(sha256(convert_to(value,'UTF8')),'hex');
END;
$$;

CREATE INDEX public_posts_source_post_digest
 ON public_posts(source_key, posta_public_post_hash(post_key));
