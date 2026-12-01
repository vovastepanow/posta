package posta

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
)

// Refresh popular exact intents, retaining only a bounded working set. Private
// demand rows are never exposed in public topic lists or search suggestions.
func (a *App) refreshPopularWarmProfiles(ctx context.Context) error {
	if !a.TBool("public_warmup_enabled") || !a.TBool("autopilot_auto") {
		return nil
	}
	rows, err := a.DB.Pool.Query(ctx, `SELECT topic_key,min(topic),count(DISTINCT user_id),max(updated_at)
 FROM source_autopilot_demands WHERE mode='auto' AND NOT paused AND posts_per_day>0 AND updated_at >= $1
 GROUP BY topic_key HAVING count(DISTINCT user_id)>=$2
 ORDER BY count(DISTINCT user_id) DESC,max(updated_at) DESC,topic_key LIMIT 100`, now()-14*86400, a.TInt("public_warm_min_users"))
	if err != nil {
		return err
	}
	type demand struct {
		key, query string
		users      int
		at         int64
	}
	var candidates []demand
	for rows.Next() {
		var d demand
		if err = rows.Scan(&d.key, &d.query, &d.users, &d.at); err != nil {
			break
		}
		candidates = append(candidates, d)
	}
	readErr := rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if readErr != nil {
		return readErr
	}
	var selected []demand
	for _, d := range candidates {
		if IsPreparedTopic(d.query) || a.TopicIsRestricted(d.query) {
			continue
		}
		selected = append(selected, d)
		if len(selected) >= a.TInt("public_warm_dynamic_max") {
			break
		}
	}
	return a.DB.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('posta-popular-warm-profiles',0))`); err != nil {
			return err
		}
		keys := []string{}
		for _, d := range selected {
			keys = append(keys, d.key)
			if _, err := tx.Exec(ctx, `INSERT INTO public_warm_profiles(topic_key,query,origin,demand_users,last_demand_at,start_after)
    VALUES($1,$2,'demand',$3,$4,$5) ON CONFLICT(topic_key) DO UPDATE SET
    enabled=true,demand_users=EXCLUDED.demand_users,last_demand_at=EXCLUDED.last_demand_at
    WHERE public_warm_profiles.origin='demand'`, d.key, d.query, d.users, d.at, now()); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `UPDATE public_warm_profiles SET enabled=false WHERE origin='demand' AND NOT(topic_key=ANY($1::text[]))`, keys)
		return err
	})
}

// Free metadata space before reaching the admission ceiling. Logical deletion
// lets PostgreSQL reuse pages; it does not promise immediate OS file shrinkage.
func (a *App) maintainPublicCatalog(ctx context.Context) {
	if a.DB == nil {
		return
	}
	_, err := a.DB.Pool.Exec(ctx, `WITH capacity AS (SELECT * FROM public_catalog_capacity WHERE singleton), victims AS (
 SELECT source_key,post_key FROM public_posts,capacity
 WHERE GREATEST(last_seen,last_accessed)<$1 OR posts>=max_posts*0.9 OR data_bytes>=max_data_bytes*0.9
 ORDER BY last_accessed,last_seen,source_key,post_key LIMIT 1000 FOR UPDATE OF public_posts SKIP LOCKED
 ) DELETE FROM public_posts p USING victims v WHERE p.source_key=v.source_key AND p.post_key=v.post_key`, now()-180*86400)
	if err != nil && ctx.Err() == nil {
		log.Printf("Общий каталог: очистка: %v", err)
	}
}

// Only evict cold *public cache* files. Personal pools, saved history and
// scheduled publications pin their files. Missing media invalidate readiness,
// but leave original URLs, descriptions, facets and searchable text intact.
func (a *App) trimPublicMedia(ctx context.Context) {
	if a.DB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	entries, err := os.ReadDir(a.Cfg.MediaDir)
	if err != nil {
		return
	}
	type file struct {
		name  string
		bytes int64
		at    time.Time
	}
	var files []file
	var total int64
	for _, e := range entries {
		if !e.Type().IsRegular() || !mediaNameRe.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return
		}
		total += info.Size()
		if time.Since(info.ModTime()) >= 24*time.Hour {
			files = append(files, file{e.Name(), info.Size(), info.ModTime()})
		}
	}
	limit, reserve := a.mediaCapacityLimits()
	target := limit * 8 / 10
	var fs syscall.Statfs_t
	if syscall.Statfs(a.Cfg.MediaDir, &fs) != nil {
		return
	}
	free := int64(fs.Bavail) * int64(fs.Bsize)
	if total < limit*9/10 && free >= reserve {
		return
	}
	if free < reserve {
		target = min(target, max(int64(0), total-(reserve-free)-(1<<30)))
	}
	sort.Slice(files, func(i, j int) bool { return files[i].at.Before(files[j].at) })
	removed := 0
	for i, f := range files {
		if i >= 200 || total <= target || ctx.Err() != nil {
			break
		}
		if _, protected := mediaProtect.Load(f.name); protected {
			continue
		}
		url := a.Cfg.MediaURL + "/" + f.name
		deleted := false
		err := a.DB.Tx(ctx, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout='500ms'`); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `LOCK TABLE pool_items,history_items,outbox IN SHARE MODE`); err != nil {
				return err
			}
			var disposable bool
			err := tx.QueryRow(ctx, `SELECT
   (EXISTS(SELECT 1 FROM public_posts WHERE strpos(data::text,$1)>0)
    OR EXISTS(SELECT 1 FROM source_autopilot_content_results WHERE strpos(post::text,$1)>0)
    OR EXISTS(SELECT 1 FROM source_autopilot_direct_results WHERE strpos(post::text,$1)>0))
   AND NOT EXISTS(SELECT 1 FROM pool_items WHERE strpos(data::text,$1)>0)
   AND NOT EXISTS(SELECT 1 FROM history_items WHERE strpos(data::text,$1)>0)
   AND NOT EXISTS(SELECT 1 FROM outbox WHERE strpos(data::text,$1)>0)`, url).Scan(&disposable)
			if err != nil || !disposable {
				return err
			}
			path := filepath.Join(a.Cfg.MediaDir, f.name)
			info, err := os.Stat(path)
			if err != nil || time.Since(info.ModTime()) < 24*time.Hour {
				return nil
			}
			if _, protected := mediaProtect.Load(f.name); protected {
				return nil
			}
			if err = os.Remove(path); err != nil {
				return err
			}
			deleted = true
			return nil
		})
		if err != nil && !deleted {
			continue
		}
		if deleted {
			total -= f.bytes
			removed++
		}
	}
	if removed > 0 {
		// Recount from actual files on the next write.
		_ = os.Remove(filepath.Join(a.Cfg.MediaDir, ".storage-state"))
		_, _ = a.DB.Pool.Exec(ctx, `UPDATE public_warm_profiles SET checked_at=0,ready_count=0,diagnosis='missing_media' WHERE enabled`)
	}
}
