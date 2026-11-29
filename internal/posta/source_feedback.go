package posta

import (
	"context"
	"math"
	"sort"
	"strings"

	"posta/internal/config"
	"posta/internal/jx"
)

// ---- Отзывы пользователей об источниках ----

type SourceFeedback struct {
	Likes, Dislikes, Votes, Users int
	Score                         float64
}

// SourceFeedbackStats — лайки и дизлайки всех пользователей по источникам темы (жалоба «ошибка подбора» — дизлайк).
func (a *App) SourceFeedbackStats(ctx context.Context, topic string) map[string]*SourceFeedback {
	stats := map[string]*SourceFeedback{}
	rows, err := a.DB.Pool.Query(ctx, `SELECT user_id, collection, data->>'source_key', data->>'topic', COALESCE(data->>'complaint_reason', '')
		FROM history_items WHERE collection IN ('liked', 'disliked', 'complaints')`)
	if err != nil {
		return stats
	}
	defer rows.Close()
	perUser := map[string]int{}
	countedUser := map[string]bool{}
	for rows.Next() {
		var userID, coll, reason string
		var key, t *string
		if rows.Scan(&userID, &coll, &key, &t, &reason) != nil || key == nil || *key == "" || strings.HasPrefix(*key, "own:") {
			continue
		}
		if coll == "complaints" && reason != "match_error" {
			continue
		}
		tt := ""
		if t != nil {
			tt = *t
		}
		if !a.TopicsAreEquivalent(tt, topic) {
			continue
		}
		userSource := userID + "\x00" + *key
		if perUser[userSource] >= 5 {
			continue
		}
		perUser[userSource]++
		s := stats[*key]
		if s == nil {
			s = &SourceFeedback{}
			stats[*key] = s
		}
		if !countedUser[userSource] {
			countedUser[userSource] = true
			s.Users++
		}
		if coll == "liked" {
			s.Likes++
		} else {
			s.Dislikes++
		}
	}
	for _, s := range stats {
		s.Votes = s.Likes + s.Dislikes
		s.Score = float64(s.Likes+1) / float64(s.Likes+s.Dislikes+2)
	}
	return stats
}

// CombinedSourceVerdicts merges topic-match outcomes with capped community votes.
// A source with many independent dislikes loses priority, while new sources
// still retain the exploration slots in sourcePollFetchSet.
func (a *App) CombinedSourceVerdicts(ctx context.Context, topic string) map[string][2]int {
	return mergeSourceFeedback(a.TopicVerdictStats(topic), a.SourceFeedbackStats(ctx, topic))
}

func mergeSourceFeedback(out map[string][2]int, feedback map[string]*SourceFeedback) map[string][2]int {
	for key, s := range feedback {
		if s.Votes < config.SourceFeedbackMinVotes || s.Users < 2 {
			continue
		}
		weight := min(s.Votes, 20)
		v := out[key]
		v[0] += int(math.Round(s.Score * float64(weight)))
		v[1] += weight
		out[key] = v
	}
	return out
}

// SourceUserMutes — источники, которые пользователь не хочет по теме (доля лайков ниже порога при достаточных оценках).
func (a *App) SourceUserMutes(h History, topic string) map[string]jx.M {
	counts := map[string]map[string]int{}
	for coll, field := range map[string]string{"liked": "likes", "disliked": "dislikes", "complaints": "complaints"} {
		for _, r := range h[coll] {
			key := jx.Str(r, "source_key")
			if key == "" || strings.HasPrefix(key, "own:") || !a.TopicSame(jx.Str(r, "topic"), topic) {
				continue
			}
			if coll == "complaints" && jx.Str(r, "complaint_reason") != "match_error" {
				continue
			}
			if counts[key] == nil {
				counts[key] = map[string]int{}
			}
			counts[key][field]++
		}
	}
	out := map[string]jx.M{}
	for key, c := range counts {
		ratings := c["likes"] + c["dislikes"] + c["complaints"]
		if ratings < config.SourceMuteMinRatings {
			continue
		}
		share := float64(c["likes"]) / math.Max(1, float64(c["likes"]+c["dislikes"]+config.SourceMuteComplaintWeight*c["complaints"]))
		if share < config.SourceMuteLikeShare {
			out[key] = jx.M{"likes": c["likes"], "ratings": ratings, "share": share}
		}
	}
	return out
}

// CombinedSourceRates — доля прошедших, смешанная с долей лайков; стабильно плохой источник — 0.
func (a *App) CombinedSourceRates(ctx context.Context, pass map[string]float64, topic string) map[string]float64 {
	for key, s := range a.SourceFeedbackStats(ctx, topic) {
		if s.Votes >= config.SourceFeedbackBanVotes && s.Users >= 3 && s.Score < config.SourceFeedbackBanScore {
			pass[key] = 0
		} else if s.Votes >= config.SourceFeedbackMinVotes && s.Users >= 2 {
			if v, ok := pass[key]; ok {
				pass[key] = (v + s.Score) / 2
			} else {
				pass[key] = s.Score
			}
		}
	}
	return pass
}

// CatalogEntryMatchesTopic — подходит ли источник теме: без topics — всем; strict — только сама тема и синонимы.
func (a *App) CatalogEntryMatchesTopic(entry jx.M, topic string, strict bool) bool {
	if jx.Bool(entry, "autopilot_managed") && !jx.Bool(entry, "autopilot_manual") {
		profile := jx.Map(jx.Map(entry, "autopilot_profiles"), autopilotTopicKey(topic))
		return profile != nil && (jx.Str(profile, "state") == "probation" || jx.Str(profile, "state") == "active")
	}
	if a.openProfilesEnabled() {
		return openManualSourceMatchesIntent(entry, topic)
	}
	if q := strings.TrimSpace(jx.Str(entry, "query")); q != "" && strings.ToLower(q) != strings.ToLower(TopicQueryOf(topic)) {
		return false
	}
	topic = TopicBase(topic)
	for _, excluded := range jx.Strs(entry, "excluded_topics") {
		if a.TopicSame(excluded, topic) {
			return false
		}
	}
	topics := jx.Strs(entry, "topics")
	if len(topics) == 0 {
		return true
	}
	for _, t := range topics {
		if strict && a.TopicSame(topic, t) || !strict && a.TopicsAreEquivalent(t, topic) {
			return true
		}
	}
	return false
}

// Manual source selections for an exact profile must survive both the
// collector's lookup and the delivery transaction. Historical selections
// for the primary subject may still supply candidates to refinements, but
// an exact exclusion takes precedence; no source selection is a verdict.
func openManualSourceMatchesIntent(entry jx.M, topic string) bool {
	full, base := literalIntentKey(topic), literalIntentKey(TopicBase(topic))
	if q := strings.TrimSpace(jx.Str(entry, "query")); q != "" && literalIntentKey(q) != literalIntentKey(TopicQueryOf(topic)) {
		return false
	}
	for _, excluded := range jx.Strs(entry, "excluded_topics") {
		if key := literalIntentKey(excluded); key == full || key == base {
			return false
		}
	}
	topics := jx.Strs(entry, "topics")
	if len(topics) == 0 {
		return true
	}
	for _, t := range topics {
		if key := literalIntentKey(t); key == full || key == base {
			return true
		}
	}
	return false
}

// QueryOwnSourcesCount — своих источников у пары «тема + уточнение».
func QueryOwnSourcesCount(d *SourceDB, key string) int {
	q := strings.ToLower(TopicQueryOf(key))
	if q == "" {
		return 0
	}
	n := 0
	for _, c := range CatalogKinds {
		for _, e := range *d.List(c.Kind) {
			if strings.ToLower(strings.TrimSpace(jx.Str(e, "query"))) == q {
				n++
			}
		}
	}
	return n
}

// SaveCatalogEntryUpdates — записи каталога [«вид:id» → запись] одной операцией.
func (a *App) SaveCatalogEntryUpdates(ctx context.Context, updates map[string]jx.M) {
	if len(updates) == 0 {
		return
	}
	a.UpdateCatalog(ctx, func(d *SourceDB) bool {
		return applyCatalogEntryUpdates(d, updates)
	})
}

func applyCatalogEntryUpdates(d *SourceDB, updates map[string]jx.M) bool {
	changed := false
	for _, c := range CatalogKinds {
		l := d.List(c.Kind)
		for i, e := range *l {
			if n, ok := updates[catalogSourceUpdateKey(c.Kind, c.Platform, jx.Str(e, "id"))]; ok {
				(*l)[i] = n
				changed = true
			}
		}
	}
	return changed
}

// SourcePreviewImages — до 4 картинок самых свежих постов (карточка на вкладке «Источники»).
func SourcePreviewImages(posts []jx.M) []string {
	p := append([]jx.M{}, posts...)
	sort.SliceStable(p, func(i, j int) bool { return jx.Int(p[i], "posted_at") > jx.Int(p[j], "posted_at") })
	var imgs []string
	for _, x := range p {
		if s := jx.Str(x, "image"); strings.HasPrefix(s, "https://") {
			imgs = append(imgs, s)
		}
	}
	imgs = uniqueStrings(imgs)
	return imgs[:min(4, len(imgs))]
}

// PopularTopics — самые частые темы пользователей.
func (a *App) PopularTopics(ctx context.Context, limit int) []string {
	rows, err := a.DB.Pool.Query(ctx, `SELECT settings->>'topic' AS t, count(*) FROM users WHERE settings->>'topic' IS NOT NULL GROUP BY 1 ORDER BY 2 DESC LIMIT $1`, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		var n int
		if rows.Scan(&t, &n) == nil && NormalizeTopic(t) != "" {
			out = append(out, NormalizeTopic(t))
		}
	}
	return out
}
