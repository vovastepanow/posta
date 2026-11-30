package posta

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"posta/internal/jx"
)

// SearchBackend — одна поисковая площадка: посты по одной формулировке, страница page (с 1). Platform — общая очередь:
// площадки с одним Platform идут по очереди (один аккаунт или один лимит), разные — параллельно.
type SearchBackend struct {
	Name     string
	Platform string
	Tunable  string // bool-переключатель в админке
	Terms    func(p QueryPlan) []string
	Search   func(u *U, q string, page int) ([]jx.M, bool, error)
	Paged    bool // площадка отдаёт страницы: номер страницы — по кругу от прохода
}

// searchPageRotate — сколько страниц по кругу листает площадка с пагинацией за проходы.
const searchPageRotate = 5

// Deduplicate before rotation. The native adapters receive at most two
// distinct queries, even if both language lists contain the same phrase.
func nativeSearchTerms(list []string, off int, limit ...int) []string {
	n := 2
	if len(limit) > 0 {
		n = max(0, limit[0])
	}
	var distinct []string
	seen := map[string]bool{}
	for _, raw := range list {
		term := strings.TrimSpace(raw)
		key := literalIntentKey(term)
		if key != "" && !seen[key] {
			seen[key] = true
			distinct = append(distinct, term)
		}
	}
	terms := DiscoveryRotate(distinct, off)
	return terms[:min(len(terms), n)]
}

// searchBackends — все площадки поиска по запросу. Встроенные поиски оборачиваются тем же интерфейсом.
func searchBackends() []SearchBackend {
	ru := func(n int) func(QueryPlan) []string {
		return func(p QueryPlan) []string { return p.RU }
	}
	en := func(n int) func(QueryPlan) []string {
		return func(p QueryPlan) []string { return p.EN }
	}
	tags := func(n int) func(QueryPlan) []string {
		return func(p QueryPlan) []string { return p.Hashtags }
	}
	// once — площадка без страниц: одна выдача на формулировку
	once := func(f func(u *U, q string) []jx.M) func(u *U, q string, page int) ([]jx.M, bool, error) {
		return func(u *U, q string, page int) ([]jx.M, bool, error) {
			return f(u, q), false, nil
		}
	}
	return []SearchBackend{
		{"Telegram", PlatformTelegram, "search_telegram", func(p QueryPlan) []string { return append(append([]string{}, p.Hashtags...), p.RU...) },
			once(func(u *U, q string) []jx.M { return u.PostSearchTelegram(q, PostSearchLimit) }), false},
		{"VK", PlatformVK, "search_vk", ru(2), once(func(u *U, q string) []jx.M { return u.PostSearchVK(q, PostSearchLimit) }), false},
		{"YouTube", PlatformRSS, "search_youtube", func(p QueryPlan) []string { return append(append([]string{}, p.RU...), p.EN...) },
			once(func(u *U, q string) []jx.M { return u.PostSearchYouTube(q, PostSearchLimit) }), false},
		{"Новости", PlatformRSS, "search_news", ru(1), once(func(u *U, q string) []jx.M { return u.queryNewsRSS(q) }), false},
		{"vc/dtf", PlatformRSS, "search_vc", ru(1), func(u *U, q string, _ int) ([]jx.M, bool, error) { return u.queryOsnovaSearch(q) }, false},
		{"TikTok", PlatformTikTok, "search_tiktok", tags(1), once(func(u *U, q string) []jx.M { return u.PostSearchTikTok(q, PostSearchLimit) }), false},
		{"Rutube", PlatformRutube, "search_rutube", ru(1), func(u *U, q string, page int) ([]jx.M, bool, error) { return u.SearchRutube(q, page) }, true},
		{"9GAG", Platform9GAG, "search_9gag", en(1), func(u *U, q string, page int) ([]jx.M, bool, error) { return u.SearchNineGAG(q, page) }, false},
		{"Lemmy", PlatformLemmy, "search_lemmy", en(1), func(u *U, q string, page int) ([]jx.M, bool, error) { return u.SearchLemmy(q, page) }, false},
		{"Mastodon", PlatformMastodon, "search_mastodon", tags(1), func(u *U, q string, page int) ([]jx.M, bool, error) { return u.SearchMastodon(q, page) }, false},
		{"Bluesky", PlatformRSS, "search_bluesky", func(p QueryPlan) []string { return append(append([]string{}, p.RU...), p.EN...) },
			func(u *U, q string, _ int) ([]jx.M, bool, error) {
				posts, err := u.autopilotSearchBlueskyPosts(q)
				return posts, false, err
			}, false},
		{"Joyreactor", PlatformJoyreactor, "search_joyreactor", ru(1), func(u *U, q string, page int) ([]jx.M, bool, error) { return u.SearchJoyreactor(q, page) }, false},
	}
}

// Authenticated results must not cross owner boundaries, including the
// outer native-search cache that wraps the individual adapter cache.
func accountSearchBackend(name string) bool {
	return strings.EqualFold(name, "telegram") || strings.EqualFold(name, "vk")
}

func searchBackendCacheKey(name, query string, page int, publicAutopilot bool, owner string) string {
	prefix := "search_engine:"
	if publicAutopilot {
		prefix = "search_engine_public_autopilot_v2:"
	}
	if accountSearchBackend(name) {
		if owner == "" || publicAutopilot {
			return "" // authenticated backends do not cache anonymous or leased results
		}
		return "search_engine_owner_v2:" + repeatDigest(owner+"\x00"+name+"\x00"+query+"\x00"+strconv.Itoa(page))
	}
	return prefix + sha1Short(name+"|"+query+"|"+strconv.Itoa(page), 20)
}

// searchBackendCall — один вызов площадки с кэшем на час; паника или ошибка — пусто, остальные площадки идут дальше.
func (u *U) searchBackendCall(b SearchBackend, q string, page int) (posts []jx.M, status string) {
	defer func() {
		if r := recover(); r != nil {
			u.Log("Поиск «%s»: %s — ошибка, пропускаю: %v", q, b.Name, r)
			posts, status = nil, "unavailable"
		}
	}()
	if u.Ctx.Err() != nil {
		return nil, "unavailable"
	}
	_, leased := u.Ctx.Value(autopilotLeaseContextKey{}).(*autopilotJob)
	key := searchBackendCacheKey(b.Name, q, page, leased, u.ID)
	var cached []jx.M
	if key != "" && u.CacheGet(u.Ctx, key, &cached) {
		return cached, searchBackendResultStatus(b.Name, cached, nil)
	}
	posts, _, err := b.Search(u, q, page)
	if u.Ctx.Err() != nil {
		return nil, "unavailable"
	}
	if err != nil {
		u.Log("Поиск «%s»: %s — %s", q, b.Name, err)
		return nil, "unavailable"
	}
	// пустой ответ не кэшируем: временный сбой площадки не должен держаться час
	if key != "" && len(posts) > 0 {
		u.CacheSet(u.Ctx, key, posts, postSearchCacheTTL)
	}
	return posts, searchBackendResultStatus(b.Name, posts, nil)
}

// Some old adapters return a slice only and swallow transport failures.
// An empty slice from such an adapter is not proof of a healthy empty response.
func searchBackendResultStatus(name string, posts []jx.M, err error) string {
	if err != nil {
		return "unavailable"
	}
	if len(posts) > 0 {
		return "ok"
	}
	switch name {
	case "vc/dtf", "Lemmy", "Mastodon", "Rutube":
		return "empty"
	default:
		return "unknown"
	}
}

// SearchEngineRun — опрос включённых площадок по формулировкам плана. off — сдвиг по кругу (страница и формулировка).
// Бюджет budget на весь опрос: то, что не успело прийти, пропускается, остальные результаты идут.
func (u *U) SearchEngineRun(plan QueryPlan, off int, budget time.Duration) (map[string][]jx.M, map[string]int) {
	return u.searchEngineRun(plan, off, budget, nil)
}

// searchEngineRun can restrict a topic pass to the platforms absent from the
// built-in Telegram/VK/YouTube search.
func (u *U) searchEngineRun(plan QueryPlan, off int, budget time.Duration, only map[string]bool) (map[string][]jx.M, map[string]int) {
	got, counts, _ := u.searchEngineRunObserved(plan, off, budget, only)
	return got, counts
}

// Statuses are accumulated only by the receiving goroutine. Late workers
// cannot mutate the discovery checkpoint after the search budget expires.
func (u *U) searchEngineRunObserved(plan QueryPlan, off int, budget time.Duration, only map[string]bool) (map[string][]jx.M, map[string]int, map[string]string) {
	return u.searchEngineRunBackends(plan, off, budget, u.selectedSearchBackends(only), (*U).searchBackendCall)
}

func (u *U) selectedSearchBackends(only map[string]bool) []SearchBackend {
	var selected []SearchBackend
	for _, b := range searchBackends() {
		if u.TBool(b.Tunable) && (only == nil || only[b.Name]) {
			selected = append(selected, b)
		}
	}
	return selected
}

func (u *U) searchEngineRunBackends(plan QueryPlan, off int, budget time.Duration, backends []SearchBackend, call func(*U, SearchBackend, string, int) ([]jx.M, string)) (map[string][]jx.M, map[string]int, map[string]string) {
	got, counts, statuses, _ := u.searchEngineRunBackendsWithLimit(plan, off, budget, backends, 2, call)
	return got, counts, statuses
}

// Ordinary and explicit collection share the same cancellable backend runner.
// Preserve the configured ordinary per-platform query limit.
func callSearchBackendSafely(worker *U, b SearchBackend, q string, page int, call func(*U, SearchBackend, string, int) ([]jx.M, string)) (posts []jx.M, status string) {
	defer func() {
		if r := recover(); r != nil {
			worker.Log("Поиск «%s»: %s — ошибка, пропускаю: %v", q, b.Name, r)
			posts, status = nil, "unavailable"
		}
	}()
	return call(worker, b, q, page)
}

func (u *U) searchEngineRunBackendsWithLimit(plan QueryPlan, off int, budget time.Duration, backends []SearchBackend, limit int, call func(*U, SearchBackend, string, int) ([]jx.M, string)) (map[string][]jx.M, map[string]int, map[string]string, map[string]int) {
	ctx, cancel := context.WithTimeout(u.Ctx, budget)
	defer cancel()
	groups := map[string][]SearchBackend{}
	planned := map[string]int{}
	var order []string
	for _, b := range backends {
		planned[b.Name] += len(nativeSearchTerms(b.Terms(plan), off, limit))
		// YouTube, news and vc/dtf share a result category, not a rate limit.
		// Run them independently so a slow YouTube lookup cannot starve RSS.
		group := b.Platform
		if b.Platform == PlatformRSS {
			group = b.Name
		}
		if _, ok := groups[group]; !ok {
			order = append(order, group)
		}
		groups[group] = append(groups[group], b)
	}
	type result struct {
		plat, name, status string
		posts              []jx.M
	}
	capacity := 1
	for _, n := range planned {
		capacity += n
	}
	results := make(chan result, capacity)
	var wg sync.WaitGroup
	for _, plat := range order {
		wg.Add(1)
		go func(list []SearchBackend) {
			defer wg.Done()
			worker := u.App.User(ctx, u.ID, u.log)
			worker.run = u.run
			for _, b := range list {
				terms := nativeSearchTerms(b.Terms(plan), off, limit)
				page := 1
				if b.Paged {
					page = 1 + off%searchPageRotate
				}
				for _, q := range terms {
					if ctx.Err() != nil {
						return
					}
					posts, status := callSearchBackendSafely(worker, b, q, page, call)
					if ctx.Err() != nil {
						return
					}
					results <- result{b.Platform, b.Name, status, posts}
				}
			}
		}(groups[plat])
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	got := map[string][]jx.M{}
	counts := map[string]int{}
	statuses := map[string]string{}
	completed := map[string]int{}
	failed := map[string]bool{}
	uncertain := map[string]bool{}
	accept := func(r result) {
		got[r.plat] = append(got[r.plat], r.posts...)
		counts[r.name] += len(r.posts)
		completed[r.name]++
		switch r.status {
		case "unavailable":
			failed[r.name] = true
		case "ok", "empty":
		default:
			uncertain[r.name] = true
		}
		recordAutopilotBackendStatus(statuses, r.name, r.status)
	}
	timedOut := false
	for waiting := true; waiting; {
		select {
		case r := <-results:
			accept(r)
		case <-done:
			waiting = false
		case <-ctx.Done():
			timedOut, waiting = true, false
		}
	}
	// уже лежащее в канале после выхода из цикла — тоже в выдачу (поздних ответов не ждём)
	for len(results) > 0 {
		r := <-results
		accept(r)
	}
	// One empty response cannot establish an empty search when another
	// planned query failed, was cancelled, or had an unknown outcome.
	// Keep positive results even if the remaining queries did not complete.
	for name, n := range planned {
		if n == 0 || statuses[name] == "ok" {
			continue
		}
		if completed[name] < n || failed[name] {
			statuses[name] = "unavailable"
		} else if uncertain[name] {
			delete(statuses, name)
		}
	}
	if timedOut || ctx.Err() != nil {
		u.Log("Поиск: истёк общий бюджет; оставшиеся запросы отменены.")
	}
	u.Log("%s", searchCountsLine(plan, counts))
	return got, counts, statuses, completed
}

// searchCountsLine — строка по площадкам для журнала прохода.
func searchCountsLine(plan QueryPlan, counts map[string]int) string {
	line := "Поиск:"
	for _, b := range searchBackends() {
		if n, ok := counts[b.Name]; ok {
			line += fmt.Sprintf(" %s %d ·", b.Name, n)
		}
	}
	return trimRunes(line, 900)
}

// SearchTest — проверка поиска без записи в пул и без полного анализа: план, опрос площадок, отбор по словам.
// Для cmd/posta «search-test»: печатает число постов по площадкам и топ-20 отобранных.
func (u *U) SearchTest(query, topic string) string {
	plan := u.QuerySearchPlan(query, topic)
	got, counts := u.SearchEngineRun(plan, 0, time.Duration(u.TInt("query_search_seconds"))*time.Second)
	ranked := rankQuerySearch(got, plan, u.TInt("content_max_age"), func(it jx.M) bool { return u.UAItemBlocked(it) != "" })
	ranked = u.queryRerank(query, topic, plan, ranked)
	var all []jx.M
	for _, plat := range []string{PlatformTelegram, PlatformVK, PlatformRSS, PlatformTikTok, PlatformRutube, Platform9GAG, PlatformLemmy, PlatformMastodon, PlatformJoyreactor} {
		all = append(all, ranked[plat]...)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "план: ru %v, en %v, хэштеги %v, обязательные %v\n", plan.RU, plan.EN, plan.Hashtags, plan.Must)
	for _, name := range []string{"Telegram", "Telegram каналы", "VK", "YouTube", "Новости", "vc/dtf", "TikTok", "Rutube", "9GAG", "Lemmy", "Mastodon", "Bluesky", "Joyreactor"} {
		if n, ok := counts[name]; ok {
			fmt.Fprintf(&b, "  %-16s %d\n", name, n)
		}
	}
	fmt.Fprintf(&b, "отобрано по словам: %d, из них площадок: %d\n", len(all), len(ranked))
	for i, it := range all[:min(len(all), 20)] {
		fmt.Fprintf(&b, "%2d. [%s] %s — %s\n", i+1, jx.Str(it, "source"), trimRunes(jx.Str(it, "title"), 80), jx.Str(it, "url"))
	}
	return b.String()
}
