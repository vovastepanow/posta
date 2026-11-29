package posta

import (
	"strings"

	"posta/internal/config"
	"posta/internal/jx"
)

// autopilotSupplyCount shares one seen set across the publication queue and
// pool, so the same content cannot satisfy two channels' demand twice.
// Repeat memory is an admission guard, not an inventory filter: inserting a
// post into the pool immediately records its repeat keys. Seeding seen with
// that memory would make every newly delivered post disappear from supply.
func autopilotSupplyCount(pool, queue []jx.M, matches func(jx.M) bool, queueReady func(jx.M) bool) int {
	seen := map[string]bool{}
	count := 0
	add := func(keys []string, eligible bool) {
		if len(keys) == 0 {
			return
		}
		duplicate := false
		valid := false
		for _, key := range keys {
			if key != "" {
				valid = true
				if seen[key] {
					duplicate = true
				}
			}
		}
		if !valid {
			return
		}
		for _, key := range keys {
			if key != "" {
				seen[key] = true
			}
		}
		if eligible && !duplicate {
			count++
		}
	}
	for _, item := range queue {
		keys := jx.Strs(jx.Map(item, "repeat_identity"), "keys")
		if len(keys) == 0 && jx.Str(item, "record") != "" {
			keys = []string{repeatDigest("image:" + jx.Str(item, "record"))}
		}
		add(keys, matches(item) && queueReady(item))
	}
	for _, item := range pool {
		if matches(item) {
			add(repeatKeys(item), true)
		}
	}
	return count
}

// autopilotSupplySnapshot holds request-local inventory and shared filters.
// Do not cache it across requests: votes, scheduling and settings may change.
type autopilotSupplySnapshot struct {
	pool, queue []jx.M
	filters     jx.M
	frozen      map[string]bool
	adult       bool
}

func (u *U) loadAutopilotSupply() (autopilotSupplySnapshot, error) {
	var snapshot autopilotSupplySnapshot
	// One statement uses the same PostgreSQL snapshot for pending and
	// scheduled posts, even when a publication is moved concurrently.
	rows, err := u.DB.Pool.Query(u.Ctx, `SELECT kind,data FROM (
		SELECT 0 AS kind, position::bigint AS ord, data FROM pool_items WHERE user_id=$1
		UNION ALL
		SELECT 1 AS kind, publish_at AS ord, data FROM outbox WHERE user_id=$1 AND status IN ('queued','telegram')
	) inventory ORDER BY kind,ord`, u.ID)
	if err != nil {
		return snapshot, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind int
		var raw []byte
		if err := rows.Scan(&kind, &raw); err != nil {
			return snapshot, err
		}
		item := jx.Unmarshal(raw)
		if item == nil {
			item = jx.M{}
		}
		if kind == 0 {
			snapshot.pool = append(snapshot.pool, item)
		} else {
			snapshot.queue = append(snapshot.queue, item)
		}
	}
	if err := rows.Err(); err != nil {
		return snapshot, err
	}
	filters := u.ContentFilterValues()
	frozen := map[string]bool{}
	if jx.Bool(filters, "active_sources_only") {
		frozen = u.FrozenSourceLabels()
	}
	adult := u.AdultAllowed()
	snapshot.filters, snapshot.frozen, snapshot.adult = filters, frozen, adult
	return snapshot, nil
}

// AutopilotAvailableSupply computes a conservative personal count without
// relying on the currently selected screen topic.
func (u *U) AutopilotAvailableSupply(topic string) (int, error) {
	snapshot, err := u.loadAutopilotSupply()
	if err != nil {
		return 0, err
	}
	return u.autopilotSupplyFromSnapshot(topic, snapshot)
}

func (u *U) autopilotSupplyFromSnapshot(topic string, snapshot autopilotSupplySnapshot) (int, error) {
	blogs, err := u.poolPersonalBlogFilter(topic)
	if err != nil {
		return 0, err
	}
	overrides := u.sourceOverridesForTopic(topic)
	key := autopilotTopicKey(topic)
	matches := func(item jx.M) bool {
		if autopilotTopicKey(jx.Str(item, "topic")) != key {
			return false
		}
		if sourceExcludedByOverride(overrides, jx.Str(item, "source_key")) {
			return false
		}
		if image := jx.Str(item, "image"); image != "" && image == jx.Str(item, "image_local") && u.MediaExisting(image) == "" {
			return false
		}
		if video := jx.Str(item, "video"); video != "" && video == jx.Str(item, "video_local") && u.MediaExisting(video) == "" {
			return false
		}
		if jx.Int(item, "album_members_assessed") > 1 && !autopilotSavedMediaReady(item, item, u.MediaExisting) {
			return false
		}
		if _, queued := item["publish_at"]; queued {
			return true
		}
		if !blogs(item) {
			return false
		}
		posted := jx.Int(item, "posted_at")
		return posted > 0 && posted <= now()+300 && !IsPostOutdated(posted, 0, config.ContentMaxAgeDays) && !poolUnavailableVideo(item) && u.poolItemFresh(item) &&
			u.PoolItemInTopic(item, topic, topic, snapshot.adult) && poolMatchesDisplayFilters(item, snapshot.filters, snapshot.frozen) && !strings.HasPrefix(ContentImageKey(item), "deleted:")
	}
	return autopilotSupplyCount(snapshot.pool, snapshot.queue, matches, outboxMediaReady), nil
}
