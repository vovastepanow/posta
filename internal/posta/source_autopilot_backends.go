package posta

import "posta/internal/jx"

type autopilotSearchBackend struct {
	name, setting string
	search func(*U, string, string, int64, map[string]bool) []DiscoveryCandidate
}

// Search order and public diagnostics are derived from the same registry.
var autopilotSearchRegistry = []autopilotSearchBackend{
	{"Telegram", "search_telegram", func(u *U, query, topic string, turn int64, known map[string]bool) []DiscoveryCandidate {
		return u.autopilotFindPublicSocial(query, PlatformTelegram, known)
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
	var enabled []func() []DiscoveryCandidate
	for _, backend := range autopilotSearchRegistry {
		if u.TBool(backend.setting) {
			enabled = append(enabled, func() []DiscoveryCandidate { return backend.search(u, query, topic, turn, known) })
		}
	}
	return enabled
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
