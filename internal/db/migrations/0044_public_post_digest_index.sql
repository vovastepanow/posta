-- Avoid rescanning every post of a publisher when validating a hashed post ID.
CREATE INDEX public_posts_source_post_digest
 ON public_posts(source_key, (encode(sha256(convert_to(post_key,'UTF8')),'hex')));
