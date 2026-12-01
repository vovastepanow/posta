package posta

import (
	"posta/internal/jx"
	"sort"
)

type autopilotSearchBackend struct {
	name, setting string
	search        func(*U, string, string, int64, map[string]bool) []DiscoveryCandidate
}

// Search order and public diagnostics are derived from the same registry.
var autopilotSearchRegistry = []autopilotSearchBackend{
	{"Telegram", "search_telegram", func(u *U, query, topic string, turn int64, known map[string]bool) []DiscoveryCandidate {
		if u.TBool("publisher_content_search") {
			posts, postErr := u.autopilotTelegramPostSearch(query)
			publishers, publisherErr := u.autopilotTelegramIndex(query)
			found := autopilotDirectoryWindow(autopilotInterleaveSearchResults([][]DiscoveryCandidate{posts, publishers}), known)
			if u.discoverySearchObservation != nil {
				status := "empty"
				if postErr != nil && publisherErr != nil {
					status = "unavailable"
				}
				if len(found) > 0 {
					status = "ok"
				}
				u.discoverySearchObservation("Telegram", query, status)
			}
			return found
		}
		return u.autopilotFindPublicSocial(query, PlatformTelegram, known, IsPreparedTopic(topic))
	}},
	{"ВКонтакте", "search_vk", func(u *U, query, topic string, turn int64, known map[string]bool) []DiscoveryCandidate {
		return u.autopilotFindPublicSocial(query, PlatformVK, known)
	}},
	{"YouTube", "search_youtube", func(u *U, query, topic string, turn int64, _ map[string]bool) []DiscoveryCandidate {
		return u.autopilotFindYouTube(query)
	}},
	{"Rutube", "search_rutube", func(u *U, query, topic string, turn int64, _ map[string]bool) []DiscoveryCandidate {
		return u.autopilotFindRutube(query, turn)
	}},
	{"TikTok", "autopilot_search_tiktok", func(u *U, query, topic string, turn int64, _ map[string]bool) []DiscoveryCandidate {
		return u.autopilotFindPublicSocial(query, PlatformTikTok, nil)
	}},
	{"Одноклассники", "autopilot_search_ok", func(u *U, query, topic string, turn int64, _ map[string]bool) []DiscoveryCandidate {
		return u.discoveryFindOK([]string{query}, topic)
	}},
	{"Bluesky", "search_bluesky", func(u *U, query, topic string, turn int64, _ map[string]bool) []DiscoveryCandidate {
		return u.discoveryFindBluesky([]string{query})
	}},
	{"Lemmy", "search_lemmy", func(u *U, query, topic string, turn int64, _ map[string]bool) []DiscoveryCandidate {
		return u.discoveryFindLemmy([]string{query}, topic)
	}},
	{"Mastodon", "search_mastodon", func(u *U, query, topic string, turn int64, _ map[string]bool) []DiscoveryCandidate {
		return u.autopilotFindMastodon(query)
	}},
	{"Reddit", "search_reddit", func(u *U, query, topic string, turn int64, _ map[string]bool) []DiscoveryCandidate {
		return u.autopilotFindReddit(query)
	}},
	{"Пикабу", "search_pikabu", func(u *U, query, topic string, turn int64, _ map[string]bool) []DiscoveryCandidate {
		return u.discoveryFindPikabu([]string{query})
	}},
	{"Хабр", "autopilot_search_habr", func(u *U, query, topic string, turn int64, _ map[string]bool) []DiscoveryCandidate {
		return u.autopilotFindHabr(query, int(turn%11))
	}},
	{"Tumblr", "autopilot_search_tumblr", func(u *U, query, topic string, turn int64, _ map[string]bool) []DiscoveryCandidate {
		return u.autopilotFindTumblr(query)
	}},
	{"Новости RSS", "search_news", func(u *U, query, topic string, turn int64, _ map[string]bool) []DiscoveryCandidate {
		return u.discoveryFindNewsFeeds([]string{query})
	}},
}

func (u *U) autopilotSearchBackends(query, topic string, turn int64, known map[string]bool) []func() []DiscoveryCandidate {
	return u.autopilotPlannedSearchBackends(query, topic, turn, known, nil)
}

// Prefer platforms that actually supplied independent useful content for this
// topic, rather than spending every cycle on a fixed tour of all directories.
// Unavailable responses are not negative evidence. Keep explicit exploration
// so newly useful platforms can be discovered without flooding the review queue.
func (u *U) autopilotPlannedSearchBackends(query, topic string, turn int64, known map[string]bool, scores jx.M) []func() []DiscoveryCandidate {
	var names []string
	byName := map[string]autopilotSearchBackend{}
	for _, backend := range autopilotSearchRegistry {
		if u.TBool(backend.setting) {
			names = append(names, backend.name)
			byName[backend.name] = backend
		}
	}
	var enabled []func() []DiscoveryCandidate
	order := autopilotSearchBackendOrder(names, scores, turn)
	if IsPreparedTopic(topic) {
		order = preparedPublisherBackendOrder(topic, query, names, turn)
	}
	for _, name := range order {
		backend := byName[name]
		enabled = append(enabled, func() []DiscoveryCandidate {
			actualQuery := preparedPublisherQuery(topic, query, backend.name)
			results := backend.search(u, actualQuery, topic, turn, known)
			if IsPreparedTopic(topic) {
				for i := range results {
					info := jx.M{}
					for k, v := range results[i].Info {
						info[k] = v
					}
					info["retrieval_query"], info["retrieval_backend"] = actualQuery, backend.name
					results[i].Info = info
				}
			}
			return results
		})
	}
	return enabled
}

func autopilotSearchBackendOrder(names []string, scores jx.M, turn int64) []string {
	order := append([]string(nil), names...)
	if len(order) == 0 {
		return order
	}
	turn = max(int64(0), turn)
	sort.SliceStable(order, func(i, j int) bool { return jx.Int(scores, order[i]) > jx.Int(scores, order[j]) })
	observed := false
	for _, name := range names {
		observed = observed || jx.Int(scores, name) != 0
	}
	if !observed || turn%4 == 0 {
		// Use a stable exploration ring. Switching its membership on a
		// modulo boundary can permanently miss an untried platform.
		step := turn
		if observed {
			step = turn / 4
		}
		first := names[step%int64(len(names))]
		for i, name := range order {
			if name == first {
				copy(order[1:i+1], order[:i])
				order[0] = first
				break
			}
		}
	}
	return order
}

func autopilotBackendStatus(enabled func(string) bool) []jx.M {
	out := make([]jx.M, 0, len(autopilotSearchRegistry))
	for _, backend := range autopilotSearchRegistry {
		out = append(out, jx.M{"name": backend.name, "enabled": enabled(backend.setting), "access": "public"})
	}
	return out
}

const autopilotDirectoryPassLimit = 8

// Preserve the provider's ranking within each group. Known identities can
// still supply query attribution, but cannot crowd out novel publishers.
func autopilotDirectoryWindow(ranked []DiscoveryCandidate, known map[string]bool) []DiscoveryCandidate {
	out := make([]DiscoveryCandidate, 0, min(autopilotDirectoryPassLimit, len(ranked)))
	for _, alreadyKnown := range []bool{false, true} {
		for _, candidate := range ranked {
			id, ok := autopilotCandidateID(candidate)
			if !ok || known[id] != alreadyKnown {
				continue
			}
			out = append(out, candidate)
			if len(out) == autopilotDirectoryPassLimit {
				return out
			}
		}
	}
	return out
}
