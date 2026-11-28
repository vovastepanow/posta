package posta

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"posta/internal/config"
)

// Preserve punctuation and all explicit qualifications in search intent.
// In particular C++, C#, and C are different requests, not aliases.
func openSearchProfileKey(query string) string {
	return literalIntentKey(query)
}

func openSearchProfileID(query string) string {
	sum := sha256.Sum256([]byte("open-search-profile:" + openSearchProfileKey(query)))
	return "t" + hex.EncodeToString(sum[:4])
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
	return a.TopicSave(ctx, &Topic{
		ID: openSearchProfileID(query), Title: query, Scope: "narrow",
		Classified: true, Smart: true, Manual: true,
	})
}

// Full compound intent keys must not truncate to the primary topic length.
func literalIntentKey(query string) string {
	return strings.ToLower(collapseSpaces(query))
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
	e := a.TopicLookup(query)
	if !a.openProfilesEnabled() || e == nil {
		return e
	}
	return &Topic{ID:e.ID, Title:e.Title, Profile:openProfileCriteria(e)}
}

// Model-generated alternatives are optional recall hints, not mandatory keywords.
// Preserve technical punctuation, years and qualifications exactly as returned.
func cleanOpenProfileQuery(query string) string {
	return trimRunes(collapseSpaces(query), 60)
}
