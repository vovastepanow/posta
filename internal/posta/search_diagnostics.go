package posta

import (
	"context"
	"runtime"
	"strings"
	"time"

	"posta/internal/jx"
)

// DiagnosticSnapshot uses existing worker health and inventory observations.
// It never calls a model, starts a collector or publishes anything.
func (a *App) DiagnosticSnapshot(ctx context.Context) jx.M {
	out := jx.M{"captured_at": time.Now().UTC(), "direct_network": a.Proxies.DirectMode()}
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	out["runtime"] = jx.M{"heap_bytes": mem.HeapAlloc, "go_sys_bytes": mem.Sys, "goroutines": runtime.NumGoroutine(), "logical_cpus": runtime.NumCPU()}
	if a.DB == nil {
		out["database"] = "unavailable"
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	start := time.Now()
	if err := a.DB.Pool.Ping(ctx); err != nil {
		out["database"] = "unavailable"
		return out
	}
	out["database"] = jx.M{"status": "ok", "latency_ms": time.Since(start).Milliseconds(), "acquired_connections": a.DB.Pool.Stat().AcquiredConns()}
	out["public_inventory"] = a.publicInventoryStatus(ctx)
	var total, fresh, lastSeen int64
	if err := a.DB.Pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER(WHERE last_seen >= $1), COALESCE(max(last_seen),0) FROM public_posts`, now()-86400).Scan(&total, &fresh, &lastSeen); err == nil {
		out["inventory_observed"] = jx.M{"total_posts": total, "seen_last_24h": fresh, "last_seen": lastSeen}
	}
	workers := jx.M{}
	for _, mode := range []string{"auto", "shadow"} {
		h := a.autopilotWorkerHealth(mode)
		workers[mode] = jx.M{"enabled": a.TBool("autopilot_" + mode), "alive": autopilotWorkerAlive(h, now()), "last_tick": h.LastTick, "panics": h.Panics, "reconcile_error": h.ReconcileError}
	}
	out["workers"] = workers
	var jobs, due, running, errorsCount int64
	if err := a.DB.Pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER(WHERE enabled AND demand_active AND next_run_at <= $1 AND lease_until <= $1),
		count(*) FILTER(WHERE lease_until > $1), count(*) FILTER(WHERE last_error <> '')
		FROM source_autopilot_jobs WHERE scope IN ('public','public:shadow')`, now()).Scan(&jobs, &due, &running, &errorsCount); err == nil {
		out["autopilot_jobs"] = jx.M{"total": jobs, "due": due, "running": running, "last_error_count": errorsCount}
	}
	if a.Proxies != nil {
		if proxies, err := a.Proxies.List(ctx); err == nil {
			// Do not return credentials, endpoints, external IPs or arbitrary
			// names; only counters and the last observed connection status.
			rows := []jx.M{}
			for _, p := range proxies {
				rows = append(rows, jx.M{"role": p.Role, "enabled": p.Enabled, "status": p.Status, "checked_at": p.LastCheckedAt, "country": p.Country, "latency_ms": p.LatencyMS, "bytes": p.BytesUsed, "requests": p.RequestsCount})
			}
			out["proxies"] = rows
		}
	}
	return out
}

// RunPublicSearchDiagnostic executes the same public adapters used by
// discovery and collection, with no user account, AI or admission writes.
// Samples are candidates, not a relevance score or delivered posts.
func (a *App) RunPublicSearchDiagnostic(ctx context.Context, query string) jx.M {
	query = strings.TrimSpace(query)
	start := time.Now()
	out := jx.M{"query": query, "scope": "public_retrieval_only", "model_calls": 0}
	if query == "" || runeLen(query) > 160 || a.TopicIsRestricted(query) {
		out["status"] = "invalid_query"
		return out
	}
	u := a.User(ctx, "", nil)
	plan := queryPlanFallbackForMode(query, true)
	out["plan"] = plan
	only := map[string]bool{"Rutube": true, "vc/dtf": true, "Lemmy": true, "Mastodon": true, "Bluesky": true}
	backends := u.selectedSearchBackends(only)
	posts, counts, statuses := u.searchEngineRunBackends(plan, 0, 25*time.Second, backends, func(worker *U, b SearchBackend, q string, page int) ([]jx.M, string) {
		items, _, err := b.Search(worker, q, page)
		return items, searchBackendResultStatus(b.Name, items, err)
	})
	routes := []jx.M{}
	for _, b := range backends {
		status := statuses[b.Name]
		if status == "" {
			status = "unknown"
		}
		routes = append(routes, jx.M{"backend": b.Name, "status": status, "raw_posts": counts[b.Name]})
	}
	out["content_routes"] = routes
	ranked := rankQuerySearch(posts, plan, a.TInt("content_max_age"), sourceReviewSensitive, true)
	out["content_candidates"] = diagnosticPostSamples(ranked)
	// Source identities and the same registry used by auto discovery.
	// Keep the probes bounded and independent so a failed provider does
	// not turn the entire report into an apparent empty search.
	sourceCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	type observed struct {
		name string
		row  jx.M
	}
	selected := map[string]bool{"YouTube": true, "Rutube": true, "ВКонтакте": true, "Telegram": true, "Bluesky": true}
	results := make(chan observed, len(autopilotSearchRegistry))
	pending := map[string]bool{}
	for _, b := range autopilotSearchRegistry {
		if !selected[b.name] || !a.TBool(b.setting) {
			continue
		}
		pending[b.name] = true
		go func(b autopilotSearchBackend) {
			row := jx.M{"backend": b.name, "status": "unavailable"}
			defer func() {
				if recover() != nil {
					row = jx.M{"backend": b.name, "status": "unavailable"}
				}
				results <- observed{b.name, row}
			}()
			worker := a.User(sourceCtx, "", nil)
			observations := map[string]string{}
			worker.discoverySearchObservation = func(name, _ string, status string) { recordAutopilotBackendStatus(observations, name, status) }
			candidates := b.search(worker, query, query, 0, nil)
			ids, _ := autopilotDiscoveryIdentities(candidates, nil)
			status := "unknown"
			if len(ids) > 0 {
				status = "ok"
			} else if sourceCtx.Err() != nil {
				status = "unavailable"
			} else {
				for _, observed := range observations {
					if observed == "unavailable" {
						status = "unavailable"
					}
				}
				if status == "unknown" {
					for _, observed := range observations {
						if observed == "empty" {
							status = "empty"
						}
					}
				}
			}
			row = jx.M{"backend": b.name, "status": status, "unique_sources": len(ids), "samples": ids[:min(12, len(ids))], "observations": observations}
			if b.name == "Telegram" {
				// The production directory is budgeted and requires a real
				// worker lease. This read-only probe has neither; web-search
				// failure alone cannot establish that Telegram is unavailable.
				row["directory_status"] = "not_checked_requires_worker"
				if len(ids) == 0 {
					row["status"] = "incomplete"
				}
			}
		}(b)
	}
	sourceRows := map[string]jx.M{}
	for len(pending) > 0 {
		select {
		case result := <-results:
			sourceRows[result.name] = result.row
			delete(pending, result.name)
		case <-sourceCtx.Done():
			for name := range pending {
				sourceRows[name] = jx.M{"backend": name, "status": "timeout"}
				delete(pending, name)
			}
		}
	}
	rows := []jx.M{}
	for _, b := range autopilotSearchRegistry {
		if row, ok := sourceRows[b.name]; ok {
			rows = append(rows, row)
		}
	}
	out["source_routes"] = rows
	if a.DB != nil && ctx.Err() == nil {
		indexCtx, stop := context.WithTimeout(ctx, 8*time.Second)
		defer stop()
		ranks, samples, err := a.BuildInventoryBenchmark(indexCtx, query, nil)
		if err != nil {
			out["index"] = jx.M{"status": "unavailable"}
		} else {
			byID := map[string]InventoryBenchmarkSample{}
			for _, sample := range samples {
				byID[sample.ID] = sample
			}
			top := []jx.M{}
			for _, id := range ranks.Open[:min(20, len(ranks.Open))] {
				p := byID[id]
				top = append(top, jx.M{"url": p.URL, "title": p.Title, "text": trimRunes(p.Text, 350), "image": p.Image, "video": p.Video, "audio": p.Audio})
			}
			out["index"] = jx.M{"status": "ok", "lexical_media_candidates": len(ranks.Open), "samples": top}
		}
	}
	out["elapsed_ms"] = time.Since(start).Milliseconds()
	out["status"] = "observed"
	return out
}

func diagnosticPostSamples(by map[string][]jx.M) []jx.M {
	rows := []jx.M{}
	for _, platform := range sortedKeys(by) {
		items := by[platform]
		samples := []jx.M{}
		for _, p := range items {
			if sourceReviewSensitive(p) || !autopilotPublicPostURL(jx.Str(p, "url"), false) {
				continue
			}
			samples = append(samples, jx.M{"url": jx.Str(p, "url"), "source": ContentSourceKey(p), "title": trimRunes(jx.Str(p, "title"), 250), "text": trimRunes(AnalysisText(p), 350), "posted_at": jx.Int(p, "posted_at"), "media": PostItemHasMedia(p)})
			if len(samples) >= 12 {
				break
			}
		}
		rows = append(rows, jx.M{"platform": platform, "ranked_candidates": len(items), "samples": samples})
	}
	return rows
}
