package posta

import (
	"sort"
	"strings"
	"time"

	"posta/internal/config"
	"posta/internal/jx"
)

// poolUnavailableVideo — ролик окончательно не загрузился и не может быть показан в подборе.
func poolUnavailableVideo(it jx.M) bool {
	return jx.Str(it, "video_via") == "ytdlp" && jx.Bool(it, "video_unavailable")
}

// poolVideoCacheLost checks the actual record, not its cover URL. A missing
// cover is shared by text posts and coverless videos and is not an identity.
func (a *App) poolVideoCacheLost(it jx.M) bool {
	missing := func(f jx.M) bool {
		local := jx.Str(f, "video_local")
		return jx.Str(f, "video") != "" && local != "" && a.MediaExisting(local) == ""
	}
	if missing(it) {
		return true
	}
	for _, f := range jx.Maps(it, "gallery") {
		if missing(f) {
			return true
		}
	}
	return false
}

// PoolWithoutLostVideo removes only records whose cached video is missing.
// Recheck under the content lock in case the worker repaired a file meanwhile.
func (u *U) PoolWithoutLostVideo(pool []jx.M) []jx.M {
	filter := func() ([]jx.M, bool) {
		out := make([]jx.M, 0, len(pool))
		hasLost := false
		for _, it := range pool {
			if u.poolVideoCacheLost(it) {
				hasLost = true
			} else if !poolUnavailableVideo(it) {
				out = append(out, it)
			}
		}
		return out, hasLost
	}
	out, hasLost := filter()
	if !hasLost {
		return out
	}
	u.PoolUpdate(func(all []jx.M) []jx.M {
		kept := make([]jx.M, 0, len(all))
		for _, it := range all {
			if !u.poolVideoCacheLost(it) {
				kept = append(kept, it)
			}
		}
		if len(kept) == len(all) {
			return nil
		}
		return kept
	})
	out, _ = filter()
	return out
}

// PoolOrder — порядок показа: по свежести поста, подряд не больше одного поста источника (если в окне есть другой).
// Темы не смешиваются; отложенные («✋») — после остальных. card_score порядок не решает.
func PoolOrder(pool []jx.M) []jx.M {
	return poolOrderWithPreference(pool, nil)
}

// Personal preferences adjust freshness by only a small bounded interval;
// the existing topic groups, postponement and source diversity still apply.
func poolOrderWithPreference(pool []jx.M, bonus func(jx.M) int64) []jx.M {
	type entry struct {
		item               jx.M
		source             string
		score, postponedAt int64
		postponed          bool
	}
	var order []string
	groups := map[string][]entry{}
	for _, it := range pool {
		t := jx.Str(it, "topic")
		if _, ok := groups[t]; !ok {
			order = append(order, t)
		}
		fresh := jx.Int(it, "posted_at")
		if fresh <= 0 {
			fresh = jx.Int(it, "pooled_at")
		}
		postponed := jx.Bool(it, "postponed_at")
		if bonus != nil && !postponed {
			fresh += bonus(it)
		}
		groups[t] = append(groups[t], entry{
			item: it, source: ContentSourceKey(it), score: fresh,
			postponedAt: jx.Int(it, "postponed_at"), postponed: postponed,
		})
	}
	out := make([]jx.M, 0, len(pool))
	for _, t := range order {
		g := groups[t]
		sort.SliceStable(g, func(a, b int) bool {
			if g[a].postponedAt != g[b].postponedAt {
				return g[a].postponedAt < g[b].postponedAt
			}
			return g[a].score > g[b].score
		})
		last := ""
		hasLast := false
		for len(g) > 0 {
			pick := 0
			if hasLast && g[0].source == last {
				for k := 1; k < len(g) && k <= config.PoolDiversityWindow; k++ {
					if g[k].source != last && g[k].postponed == g[0].postponed {
						pick = k
						break
					}
				}
			}
			chosen := g[pick]
			// Shift only the bounded prefix, not every remaining entry.
			copy(g[1:pick+1], g[:pick])
			g = g[1:]
			last, hasLast = chosen.source, true
			out = append(out, chosen.item)
		}
	}
	return out
}

// PruneOldPool removes collected posts after a week, including archived fallback items.
func poolPruneTimestamp(item jx.M) int64 {
	at := jx.Int(item, "pooled_at")
	if at <= 0 {
		at = jx.Int(item, "timestamp")
	}
	return at
}

func poolNeedsMaintenance(item jx.M, cutoff int64) bool {
	at := poolPruneTimestamp(item)
	return at <= 0 || at < cutoff || poolUnavailableVideo(item)
}

// Maintain the existing age and failed-video policies in one transaction.
// Return the exact resulting snapshot for the current display request.
func (u *U) maintainedPool() ([]jx.M, error) {
	at := now()
	cutoff := at - 7*24*60*60
	snapshot, err := u.poolLoadChecked(u.Ctx, u.DB.Pool, u.ID)
	if err != nil {
		return nil, err
	}
	needed := false
	for _, item := range snapshot {
		if poolNeedsMaintenance(item, cutoff) {
			needed = true
			break
		}
	}
	if !needed {
		return snapshot, nil
	}
	var before []jx.M
	after, err := u.PoolUpdate(func(pool []jx.M) []jx.M {
		kept := make([]jx.M, 0, len(pool))
		changed := false
		for _, item := range pool {
			ts := poolPruneTimestamp(item)
			if poolUnavailableVideo(item) || ts > 0 && ts < cutoff {
				changed = true
				continue
			}
			if ts <= 0 {
				item["pooled_at"] = at
				changed = true
			}
			kept = append(kept, item)
		}
		if !changed {
			return nil
		}
		before = pool
		return kept
	})
	if err != nil {
		return nil, err
	}
	if before != nil {
		u.MediaReleaseRemoved(u.Ctx, before, after)
	}
	return after, nil
}

func PoolItemIsFresh(item jx.M, at int64) bool {
	if !jx.Has(item, "pooled_at") {
		return true
	}
	if at == 0 {
		at = now()
	}
	return at-jx.Int(item, "pooled_at") <= config.PoolMaxAgeSeconds
}

// PoolStampLegacy — старым записям без метки попадания в пул ставит её сейчас.
func (u *U) PoolStampLegacy() {
	_, _ = u.stampedPool()
}

// Avoid taking the content write lock on every heartbeat when all records
// already have timestamps. Return the checked snapshot for quota calculation.
func (u *U) stampedPool() ([]jx.M, error) {
	pool, err := u.poolLoadChecked(u.Ctx, u.DB.Pool, u.ID)
	if err != nil {
		return nil, err
	}
	for _, item := range pool {
		if !jx.Has(item, "pooled_at") {
			return u.PoolUpdate(func(current []jx.M) []jx.M {
				changed := false
				at := now()
				for _, it := range current {
					if !jx.Has(it, "pooled_at") {
						it["pooled_at"] = at
						changed = true
					}
				}
				if changed {
					return current
				}
				return nil
			})
		}
	}
	return pool, nil
}

// PoolTopicCount counts fresh records available under the current filters,
// not hidden records that happen to occupy storage.
func (u *U) PoolTopicCount(key string) int {
	visible, err := u.poolVisibilityFilter(key)
	if err != nil {
		return 0
	}
	return len(u.visibleFreshPool(u.Pool(), key, visible))
}

// PoolArchiveItems — старые записи с кэшированным медиа: показываются, пока сборщик медленный.
func (u *U) PoolArchiveItems(frozen map[string]bool) []jx.M {
	var out []jx.M
	for _, it := range u.Pool() {
		if PoolItemIsFresh(it, 0) || frozen[strings.ToLower(jx.Str(it, "source"))] || jx.Bool(it, "proposal_hidden") {
			continue
		}
		if jx.Str(it, "image_local") != "" || jx.Str(it, "video_local") != "" {
			out = append(out, it)
		}
	}
	return out
}

func (u *U) ContentPoolNeedsFill(key string) bool {
	pool, err := u.stampedPool()
	if err != nil {
		return false
	}
	_, allowed, err := u.poolRefillStateFrom(pool, key, u.TInt("pool_target"))
	return err == nil && allowed
}

// ResetProjectData — пустые пул и история пользователя; каталог общий и остаётся.
func (u *U) ResetProjectData() int {
	u.PoolUpdate(func([]jx.M) []jx.M { return []jx.M{} })
	u.HistoryUpdate(func(History) History { return EmptyHistory() })
	return u.MediaCleanup(u.AllUsersPoolItems(u.Ctx), false, false)
}

// ---- Живость тредов Двача у записей пула ----

// PruneDeadPoolItems — убирает записи удалённых тредов и постов. Раз в PoolLivenessInterval; nil — ещё рано.
func (u *U) PruneDeadPoolItems(dryRun, force, logIt bool) jx.M {
	if !force && now()-u.CheckedAt("threads") < config.PoolLivenessInterval {
		return nil
	}
	pool := u.Pool()
	type th struct{ board, thread string }
	var threads []th
	seen := map[string]bool{}
	for _, it := range pool {
		b, t := jx.Str(it, "board"), jx.Str(it, "thread_id")
		if b != "" && t != "" && !seen[b+"/"+t] {
			seen[b+"/"+t] = true
			threads = append(threads, th{b, t})
		}
	}
	if len(threads) > config.PoolLivenessMaxThreads {
		threads = threads[:config.PoolLivenessMaxThreads]
	}
	states := map[string]any{} // false — удалён, map — живые посты, nil — неизвестно
	gone := 0
	for _, t := range threads {
		state, posts := u.DvachThreadState(t.board, t.thread)
		switch state {
		case "gone":
			states[t.board+"/"+t.thread] = false
			gone++
		case "alive":
			nums := map[string]bool{}
			for _, p := range posts {
				nums[jx.Str(p, "num")] = true
			}
			states[t.board+"/"+t.thread] = nums
		default:
			states[t.board+"/"+t.thread] = nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	isGone := func(it jx.M) bool {
		s := states[jx.Str(it, "board")+"/"+jx.Str(it, "thread_id")]
		if s == false {
			return true
		}
		if nums, ok := s.(map[string]bool); ok && jx.Str(it, "post_id") != "" && !nums[jx.Str(it, "post_id")] {
			return true
		}
		return false
	}
	removed := 0
	if !dryRun {
		after, _ := u.PoolUpdate(func(p []jx.M) []jx.M {
			var kept []jx.M
			removed = 0
			for _, it := range p {
				if isGone(it) {
					removed++
				} else {
					kept = append(kept, it)
				}
			}
			if removed == 0 {
				return nil
			}
			if kept == nil {
				kept = []jx.M{}
			}
			return kept
		})
		if removed > 0 {
			u.MediaReleaseRemoved(u.Ctx, pool, after)
		}
		u.MarkChecked("threads")
	} else {
		for _, it := range pool {
			if isGone(it) {
				removed++
			}
		}
	}
	if logIt && removed > 0 {
		u.Log("Проверка тредов: проверено %d, удалённых тредов %d, убрано записей из пула: %d.", len(states), gone, removed)
	}
	return jx.M{"threads": len(states), "gone": gone, "removed": removed}
}
