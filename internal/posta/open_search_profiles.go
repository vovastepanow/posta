package posta

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"posta/internal/config"
	"posta/internal/jx"
)

// Preserve punctuation and all explicit qualifications in search intent.
// In particular C++, C#, and C are different requests, not aliases.
func openSearchProfileKey(query string) string {
	return literalIntentKey(query)
}

func openSearchProfileID(query string) string {
	sum := sha256.Sum256([]byte("open-search-profile:" + openSearchProfileKey(query)))
	return "t" + hex.EncodeToString(sum[:16])
}

func (a *App) openProfilesEnabled() bool {
	// Retrieval can be disabled independently; it must never restore the tree.
	return a != nil && a.DB != nil
}

func (a *App) exactSearchProfile(query string) *Topic {
	if a == nil || a.catalog == nil {
		return nil
	}
	key := openSearchProfileKey(query)
	if key == "" {
		return nil
	}
	return a.topicIdx().byLiteral[key]
}

func (a *App) ensureOpenSearchProfile(ctx context.Context, query string) (*Topic, error) {
	query = normalizeSearchIntent(query)
	if query == "" {
		return nil, Bad("Пустой поисковый запрос.")
	}
	if e := a.exactSearchProfile(query); e != nil {
		return e, nil
	}
	// Check again inside the catalog transaction. A different process may
	// have created the profile (and generated criteria) since our read.
	// An ensure operation must never overwrite that profile.
	key := openSearchProfileKey(query)
	entry := NormalizeTopicEntry(&Topic{
		ID: openSearchProfileID(query), Title: query, Scope: "narrow",
		Classified: true, Smart: true, Manual: true,
	})
	var conflict bool
	next, err := a.UpdateCatalog(ctx, func(d *SourceDB) bool {
		for _, t := range d.Topics {
			if openSearchProfileKey(t.Title) == key {
				return false
			}
			if t.ID == entry.ID {
				conflict = true
				return false
			}
		}
		d.Topics = append(d.Topics, entry)
		return true
	})
	if err != nil {
		return nil, err
	}
	if conflict {
		return nil, Bad("Конфликт идентификаторов поисковых профилей.")
	}
	for _, t := range next.Topics {
		if openSearchProfileKey(t.Title) == key {
			return t, nil
		}
	}
	return nil, Bad("Поисковый профиль не сохранён.")
}

// Full compound intent keys must not truncate to the primary topic length.
func literalIntentKey(query string) string {
	return strings.ToLower(collapseSpaces(query))
}

// Ephemeral profile caches use a full digest, rather than a punctuation-
// stripping legacy key or the short identifier used by the profile UI.
func literalIntentDigest(query string) string {
	sum := sha256.Sum256([]byte(literalIntentKey(query)))
	return hex.EncodeToString(sum[:])
}

// The complete request may contain two primary expressions and a refinement.
// Do not truncate it to the length of one UI input.
func normalizeSearchIntent(query string) string {
	return trimRunes(collapseSpaces(query), 2*config.TopicMaxLength+config.TopicQueryMaxLen+6)
}

func NormalizeOpenQuery(query string) string {
	return trimRunes(collapseSpaces(query), config.TopicQueryMaxLen)
}

// A criteria record belongs to the exact request, never to its previous
// position in the old tree. Old criteria are regenerated lazily.
func openProfileCriteria(e *Topic) *TopicProfile {
	if e == nil || e.Profile == nil || e.Profile.V != TopicProfileVersion ||
		e.Profile.OpenIntent == "" || e.Profile.OpenIntent != openSearchProfileKey(e.Title) {
		return nil
	}
	return e.Profile
}

// Keep historical metadata in storage for moderation and compatibility,
// but do not expose it to discovery as search instructions.
func (a *App) discoveryIntentProfile(query string) *Topic {
	if prepared := preparedTopicByTitle(query); prepared != nil {
		return &Topic{Title: prepared.Title, About: prepared.Description, Profile: preparedTopicProfile(query)}
	}
	e := a.TopicLookup(query)
	if !a.openProfilesEnabled() || e == nil {
		return e
	}
	return &Topic{ID: e.ID, Title: e.Title, Profile: openProfileCriteria(e)}
}

// Model-generated alternatives are optional recall hints, not mandatory keywords.
// Preserve technical punctuation, years and qualifications exactly as returned.
func cleanOpenProfileQuery(query string) string {
	return trimRunes(collapseSpaces(query), 60)
}

// Search profiles may be reused internally, but an arbitrary user's query
// is not a public directory entry. Expose only starter queries, the current
// user's settings and that user's explicit autopilot subscriptions.
func visibleSearchProfileKeys(current []string, demands []autopilotDemandSettings) map[string]bool {
	keys := map[string]bool{}
	for _, topic := range publicWarmSeedQueries {
		keys[literalIntentKey(topic)] = true
	}
	for _, topic := range current {
		if key := literalIntentKey(topic); key != "" {
			keys[key] = true
		}
	}
	for _, demand := range demands {
		if key := literalIntentKey(demand.Topic); key != "" {
			keys[key] = true
		}
	}
	return keys
}

func (u *U) VisibleSearchProfiles() []*Topic {
	var demands []autopilotDemandSettings
	if u.DB != nil && u.ID != "" {
		// If the subscription store is unavailable, fail closed for those
		// entries rather than returning every profile in the global registry.
		demands, _ = listAutopilotDemands(u.Ctx, u.DB.Pool, u.ID)
	}
	keys := visibleSearchProfileKeys([]string{u.CurrentTopic(), u.CurrentTopic2(), u.SearchTopicKey()}, demands)
	var out []*Topic
	for _, profile := range u.TopicRegistry() {
		if keys[literalIntentKey(profile.Title)] && (u.AdultAllowed() || !u.TopicIsRestricted(profile.Title)) {
			out = append(out, profile)
		}
	}
	return out
}

func (u *U) VisibleSearchProfileByID(id string) *Topic {
	for _, profile := range u.VisibleSearchProfiles() {
		if profile.ID == id {
			return profile
		}
	}
	return nil
}

// Only merge the generated criteria, never the stale catalog entry that
// existed before an LLM request. A concurrent valid generation wins.
func (a *App) saveOpenGeneratedProfile(ctx context.Context, previous *Topic, built *TopicProfile) (*TopicProfile, error) {
	if previous == nil || built == nil {
		return nil, Bad("Не удалось подготовить критерии поиска.")
	}
	candidate := *previous
	candidate.Profile = cleanProfile(built)
	if openProfileCriteria(&candidate) == nil {
		return nil, Bad("Критерии не соответствуют поисковому запросу.")
	}
	var saved *TopicProfile
	_, err := a.UpdateCatalog(ctx, func(d *SourceDB) bool {
		for i, current := range d.Topics {
			if current.ID != previous.ID || literalIntentKey(current.Title) != literalIntentKey(previous.Title) {
				continue
			}
			if p := openProfileCriteria(current); p != nil && string(jx.Marshal(current.Profile)) != string(jx.Marshal(previous.Profile)) {
				saved = p
				return false
			}
			updated := *current
			updated.Profile = candidate.Profile
			d.Topics[i] = &updated
			saved = updated.Profile
			return true
		}
		return false
	})
	if err != nil {
		return nil, err
	}
	if saved == nil {
		return nil, Bad("Поисковый профиль изменён или удалён.")
	}
	return saved, nil
}
