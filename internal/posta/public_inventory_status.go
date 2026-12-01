package posta

import (
	"context"
	"time"

	"posta/internal/jx"
)

// Aggregate only eligible shared catalog data, never private user queries or
// content. Cache this bounded diagnostic independently of the feed path.
func (a *App) publicInventoryStatus(ctx context.Context) jx.M {
	if a.catalog == nil || a.DB == nil {
		return jx.M{"available": false}
	}
	const cacheKey = "public_inventory_status:v2"
	if a.Mem != nil {
		if cached, ok := a.Mem.Get(cacheKey); ok {
			if result, ok := cached.(jx.M); ok {
				return result
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	model := ""
	if a.LLM != nil {
		if target := a.LLM.SourceEmbeddingTarget(); !target.Empty() {
			model = target.String() + publicEmbeddingVersion
		}
	}
	visualModel := ""
	if a.localVisual != nil {
		visualModel = a.localVisual.model
	}
	var posts, sources, embeddings, visual, media, pendingMedia int64
	var hnsw bool
	allowed := a.publicEmbeddingSources()
	err := a.DB.Pool.QueryRow(ctx, `SELECT count(*), count(DISTINCT p.source_key),
		count(*) FILTER(WHERE EXISTS(SELECT 1 FROM public_post_embeddings e
			WHERE e.source_key=p.source_key AND e.post_key=p.post_key AND e.model=$2)),
		count(*) FILTER(WHERE EXISTS(SELECT 1 FROM public_post_embeddings e
			WHERE e.source_key=p.source_key AND e.post_key=p.post_key AND e.model=$3)),
		count(*) FILTER(WHERE m.description IS NOT NULL),
		count(*) FILTER(WHERE m.description IS NULL AND (coalesce(p.data->>'image','') <> ''
			OR coalesce(p.data->>'video','') <> '' OR coalesce(p.data->>'audio','') <> ''
			OR coalesce(p.data->'gallery','[]'::jsonb) NOT IN ('[]'::jsonb,'null'::jsonb))),
		to_regclass('public_post_embeddings_hnsw') IS NOT NULL
		FROM public_posts p LEFT JOIN public_post_media_observations m USING(source_key,post_key)
		WHERE p.source_key=ANY($1::text[]) AND `+publicEmbeddingSafeSQL, allowed, model, visualModel).
		Scan(&posts, &sources, &embeddings, &visual, &media, &pendingMedia, &hnsw)
	if err != nil {
		return jx.M{"available": false}
	}
	result := jx.M{"available": true, "open_search_enabled": a.TBool("public_open_search"), "checked_at": now(), "eligible_posts": posts,
		"eligible_sources": sources, "current_embeddings": embeddings, "media_descriptions": media,
		"media_without_description": pendingMedia, "embedding_configured": model != "", "pgvector_index": hnsw,
		"visual_embeddings": visual, "local_visual_configured": visualModel != "",
		"local_visual_socket_present": a.localVisual.ready()}
	var count, bytes, maxCount, maxBytes, facets int64
	if a.DB.Pool.QueryRow(ctx, `SELECT posts,data_bytes,max_posts,max_data_bytes,(SELECT count(*) FROM public_post_facets) FROM public_catalog_capacity WHERE singleton`).Scan(&count, &bytes, &maxCount, &maxBytes, &facets) == nil {
		result["catalog_capacity"] = jx.M{"posts": count, "data_bytes": bytes, "max_posts": maxCount, "max_data_bytes": maxBytes, "posts_with_facets": facets}
	}
	mediaLimit, diskReserve := a.mediaCapacityLimits()
	result["media_max_bytes"], result["disk_reserve_bytes"] = mediaLimit, diskReserve
	if a.Mem != nil {
		a.Mem.Set(cacheKey, result, 2*time.Minute)
	}
	return result
}
