package posta

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"posta/internal/config"
	"posta/internal/jx"
)

// ---- Бережный опрос источников: интервал по активности ----

// SourcePollInterval — средний промежуток между постами / 2, в пределах SourcePollMin..SourcePollMax.
func SourcePollInterval(activity jx.M) int64 {
	pw := jx.Float(activity, "per_week")
	if pw <= 0 {
		return config.SourcePollMax
	}
	return int64(math.Max(config.SourcePollMin, math.Min(config.SourcePollMax, 7*config.DaySeconds/pw/2)))
}

func sourcePollOverdue(e jx.M, at int64) bool {
	act := jx.Map(e, "activity")
	if act == nil {
		return true
	}
	return at-jx.Int(act, "checked_at") >= SourcePollInterval(act)
}

func sourcePollLateness(e jx.M, at int64) float64 {
	act := jx.Map(e, "activity")
	if act == nil {
		return math.Inf(1)
	}
	return float64(at-jx.Int(act, "checked_at")) / float64(SourcePollInterval(act))
}

func SourcePollCacheKey(platform, id string) string {
	prefix := "source_posts:"
	if platform == PlatformRSS {
		if _, ok := canonicalYouTubeFeed(id); ok {
			// Never read the old ambiguous, case-folded YouTube cache.
			prefix = "source_posts:v2:"
		}
	}
	h := sha1.Sum([]byte(sourcePollMapKey(platform, id)))
	return prefix + hex.EncodeToString(h[:])
}

func personalSourcePollKey(uid, platform, id string) string {
	return "personal:" + uid + ":" + SourcePollCacheKey(platform, id)
}

// SourcePollFetchSet — кому идти в сеть на этом проходе: без кэша или с просроченным опросом, самые просроченные первыми.
func SourcePollFetchSet(entries map[string]jx.M, cached map[string]bool, at int64, limit int) []string {
	return sourcePollFetchSet(entries, cached, at, limit, nil)
}

// sourcePollFetchSet reserves part of the budget for overdue sources, so weak
// and untested sources can recover. The rest favours sources whose posts have
// passed the full analysis for this topic. A prior keeps small samples neutral.
func sourcePollFetchSet(entries map[string]jx.M, cached map[string]bool, at int64, limit int, verdicts map[string][2]int) []string {
	type need struct {
		key                string
		lateness, priority float64
	}
	var list []need
	for k, e := range entries {
		if cached[k] && !sourcePollOverdue(e, at) {
			continue
		}
		late := sourcePollLateness(e, at)
		if !cached[k] || math.IsInf(late, 0) {
			late = 1
		}
		parts := strings.SplitN(k, "|", 2)
		var v [2]int
		if len(parts) == 2 {
			v = verdicts[SourceIDFor(parts[0], jx.Str(e, "id"))]
		}
		rate := float64(v[0]+2) / float64(v[1]+4)
		list = append(list, need{k, late, rate})
	}
	limit = min(len(list), max(0, limit))
	if limit == 0 {
		return nil
	}
	// Quality ranks the bulk; lateness breaks ties and provides an independent
	// exploration slot. Only eligible (due or uncached) sources are considered.
	sort.Slice(list, func(i, j int) bool {
		if list[i].priority != list[j].priority {
			return list[i].priority > list[j].priority
		}
		if list[i].lateness != list[j].lateness {
			return list[i].lateness > list[j].lateness
		}
		return list[i].key < list[j].key
	})
	explore := limit / 4
	if limit >= 2 && explore == 0 {
		explore = 1
	}
	chosen := map[string]bool{}
	out := make([]string, 0, limit)
	for _, n := range list[:limit-explore] {
		out = append(out, n.key)
		chosen[n.key] = true
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].lateness != list[j].lateness {
			return list[i].lateness > list[j].lateness
		}
		return list[i].key < list[j].key
	})
	for _, n := range list {
		if len(out) == limit {
			break
		}
		if !chosen[n.key] {
			out = append(out, n.key)
		}
	}
	return out
}

// ---- «Добавить источник» вручную ----

const sourceAddPerDay = 20

var (
	atNameRe     = regexp.MustCompile(`^@([A-Za-z0-9_]+)$`)
	tmeLinkAddRe = regexp.MustCompile(`(?i)^(?:https?://)?(?:www\.)?(?:t|telegram)\.me/(?:s/)?([^/?#]+)`)
	vkClubRe     = regexp.MustCompile(`(?i)^(club|public)(\d+)$`)
	vkLinkRe     = regexp.MustCompile(`(?i)^(?:https?://)?(?:m\.)?vk\.(?:com|ru)/([^/?#]+)`)
	okLinkRe     = regexp.MustCompile(`(?i)^https?://(?:m\.)?ok\.ru(?:[/?#]|$)`)
	tiktokLinkRe = regexp.MustCompile(`(?i)^https?://(?:(?:www|m|vm|vt)\.)?tiktok\.com(?:[/?#]|$)`)
	httpLinkRe   = regexp.MustCompile(`(?i)^https?://`)
	badLinkRe    = regexp.MustCompile(`[\s<>"']`)
)

// SourceParseLink — ссылка → площадка и id.
func (a *App) SourceParseLink(input string) (string, string, error) {
	input = strings.TrimSpace(input)
	if input == "" || len(input) > 300 || badLinkRe.MatchString(input) {
		return "", "", Bad("Вставьте одну ссылку: на Telegram-канал, паблик VK или сайт.")
	}
	m := atNameRe.FindStringSubmatch(input)
	if m == nil {
		m = tmeLinkAddRe.FindStringSubmatch(input)
	}
	if m != nil {
		name := m[1]
		if strings.HasPrefix(name, "+") || strings.ToLower(name) == "joinchat" {
			return "", "", Bad("Закрытые каналы не читаются: нужна публичная ссылка t.me/имя")
		}
		low := strings.ToLower(name)
		if !IsValidTelegramChannel(name) || (contains(telegramReservedPaths, low) && low != "durov") {
			return "", "", Bad("Не похоже на публичный Telegram-канал: нужна ссылка t.me/имя.")
		}
		return PlatformTelegram, name, nil
	}
	if m := vkClubRe.FindStringSubmatch(input); m != nil {
		return PlatformVK, strings.ToLower(m[1]) + m[2], nil
	}
	if m := vkLinkRe.FindStringSubmatch(input); m != nil {
		if !IsValidVKDomain(m[1]) {
			return "", "", Bad("Не похоже на ссылку на паблик VK: нужна vk.com/имя.")
		}
		return PlatformVK, m[1], nil
	}
	if okLinkRe.MatchString(input) {
		id, err := a.OKGroupID(input)
		return PlatformOK, id, err
	}
	if tiktokLinkRe.MatchString(input) {
		u, err := a.TikTokUserFromLink(input)
		return PlatformTikTok, u, err
	}
	if httpLinkRe.MatchString(input) {
		feed, err := a.RSSKnownFeed(input)
		if err != nil {
			return "", "", err
		}
		if feed == "" {
			if feed, err = a.RSSDiscover(input); err != nil {
				return "", "", err
			}
		}
		if !IsValidRSSURL(feed) {
			return "", "", Bad("Адрес ленты должен начинаться с https:// и быть не длиннее 500 символов.")
		}
		return PlatformRSS, feed, nil
	}
	return "", "", Bad("Не понял ссылку. Telegram: t.me/канал · VK: vk.com/паблик · сайт или блог: адрес страницы.")
}

func (a *App) sourceVKTitle(domain string) string {
	if !a.VKCanRead(a.ctxOrBg()) {
		return domain
	}
	r, err := a.VKAPI(a.ctxOrBg(), "groups.getById", url.Values{"group_id": {domain}}, true)
	if err != nil {
		return domain
	}
	if g := jx.Maps(r, "groups"); len(g) > 0 {
		if t := trimRunes(CleanHTMLText(jx.Str(g[0], "name")), 120); t != "" {
			return t
		}
	}
	return domain
}

// SourceProbe — название и свежие посты с картинками.
func (u *U) SourceProbe(platform, id string) (string, []jx.M, error) {
	var name string
	var posts []jx.M
	var err error
	switch platform {
	case PlatformTelegram:
		info := u.TelegramChannelInfo(id, 10)
		if info == nil {
			return "", nil, Bad("Канал не найден или закрыт: нужна публичная ссылка t.me/имя.")
		}
		name, posts = jx.Str(info, "title"), jx.Maps(info, "posts")
	case PlatformVK:
		name = u.sourceVKTitle(id)
		if u.VKCanRead(u.Ctx) {
			posts = u.BuildVKPreviewPosts(u.Ctx, jx.M{"id": id}, 10, false, 120)
		} else {
			posts, err = u.vkPublicPosts(id, name, 10, false, 120)
		}
	case PlatformRSS:
		if user := instagramProfileName(id); user != "" {
			name = "@" + user
		} else {
			name = u.RSSFeedTitle(id)
		}
		posts, err = u.RSSFetchPosts(id, config.RSSPostsPerFeed, "", false, false)
	case PlatformOK:
		page, e := u.OKGroupHTML(id)
		if e != nil {
			return "", nil, e
		}
		name, posts = OKTitleFromHTML(page, id), OKParseFeed(page, id, OKPostsPerGroup, "")
	case PlatformTikTok:
		name = "@" + id
		posts, err = u.TikTokFetchPosts(u.Ctx, id, TikTokPostsPerAccount, "")
	}
	if err != nil {
		return "", nil, err
	}
	var fresh []jx.M
	for _, p := range posts {
		if jx.Str(p, "image") != "" && !IsPostOutdated(jx.Int(p, "posted_at"), 0, config.ContentMaxAgeDays) {
			fresh = append(fresh, p)
		}
	}
	return name, fresh, nil
}

func (u *U) sourceAddQuotaTake() error {
	key := "source_add:" + u.ID + ":" + time.Now().Format("2006-01-02")
	n, _ := KVUpdate(u.App, u.Ctx, key, 48*time.Hour, func(n int, _ bool) *int { n++; return &n })
	if n > sourceAddPerDay {
		return Bad("Сегодня добавлено слишком много источников: попробуйте завтра (до %d в сутки).", sourceAddPerDay)
	}
	return nil
}

// SourceAddManual — источник в каталог с темой пользователя.
func (u *U) SourceAddManual(input, topic string) (jx.M, error) {
	platform, id, err := u.SourceParseLink(input)
	if err != nil {
		return nil, err
	}
	if err := u.sourceAddQuotaTake(); err != nil {
		return nil, err
	}
	name, posts, err := u.SourceProbe(platform, id)
	if err != nil {
		return nil, err
	}
	if len(posts) == 0 {
		return nil, Bad("В источнике нет свежих постов с картинками.")
	}
	sid := SourceIDFor(platform, id)
	uaPosts := 0
	for _, p := range posts {
		if u.UAItemBlocked(p) != "" {
			uaPosts++
		}
	}
	if u.UASourceBlocked(sid, jx.M{"title": name}) != "" || uaPosts >= 2 {
		u.registryUpsert(registryWrite{SourceID: sid, Platform: platform, Name: name, Status: RegStatusUkraine, Reason: "украинский источник"})
		return nil, Bad("Украинские источники в Posta недоступны.")
	}
	added := false
	_, err = u.UpdateCatalog(u.Ctx, func(d *SourceDB) bool {
		added = u.addManualCatalogSource(d, platform, id, name, topic, SourcePreviewImages(posts))
		var votes []jx.M
		for _, v := range d.Votes {
			if !(jx.Str(v, "source_id") == sid && jx.Str(v, "vote") == "reject" && u.TopicSame(jx.Str(v, "topic"), topic)) {
				votes = append(votes, v)
			}
		}
		d.Votes = orEmptyList(votes)
		return true
	})
	if err != nil {
		return nil, err
	}
	u.registryUpsert(registryWrite{SourceID: sid, Platform: platform, Name: name, URL: registryURL(platform, id), Status: RegStatusCatalog,
		Reason: "добавлен вручную", Owner: true})
	return jx.M{"platform": platform, "id": id, "name": name, "added": added, "posts": len(posts)}, nil
}

func orEmptyList(l []jx.M) []jx.M {
	if l == nil {
		return []jx.M{}
	}
	return l
}

// ---- Поиск постов встроенными поисками площадок ----

const (
	postSearchSeconds     = 60
	PostSearchLimit       = 30
	postSearchDateLookups = 3
	postSearchCacheTTL    = time.Hour
	tgSearchChannelPages  = 15
	tiktokSearchAuthors   = 2
)

func postSearchCacheKey(platform, query, owner string) string {
	if accountSearchBackend(platform) {
		if owner == "" {
			return ""
		}
		return "post_search_owner_v2:" + repeatDigest(owner+"\x00"+platform+"\x00"+query)
	}
	return "post_search:" + sha1Short(platform+"|"+query, 20)
}

func (u *U) postSearchCached(platform, query string, fetch func() ([]jx.M, bool, error)) []jx.M {
	key := postSearchCacheKey(platform, query, u.ID)
	var cached []jx.M
	if key != "" && u.CacheGet(u.Ctx, key, &cached) {
		return cached
	}
	posts, ran, err := fetch()
	if err != nil {
		u.Log("Поиск постов %s «%s»: %s", platform, query, err)
		return nil
	}
	if !ran {
		return nil
	}
	if key != "" {
		u.CacheSet(u.Ctx, key, orEmptyList(posts), postSearchCacheTTL)
	}
	return posts
}

var spacesAllRe = regexp.MustCompile(`\s+`)

// Search the literal request first. Model-generated alternatives are taken
// only from a profile built for this exact intent, not historical entities.
func (u *U) PostSearchCandidates(topic string) []string {
	intent := collectorRetrievalQuery(topic, u.CurrentQuery(), true)
	return ordinaryPostSearchCandidates(intent, u.TopicProfileForPrompts(intent))
}

func ordinaryPostSearchCandidates(intent string, profile *TopicProfile) []string {
	// Preserve the literal intent first, but also search the explicit subject
	// when there is no generated profile. Exclusions remain admission rules.
	p := &TopicProfile{}
	if profile != nil {
		p.Queries = append(p.Queries, profile.Queries...)
	}
	p.Queries = append(p.Queries, queryPlanFallbackForMode(intent, true).RU...)
	return literalPostSearchCandidates(intent, p)
}

func literalPostSearchCandidates(intent string, profile *TopicProfile) []string {
	var variants []string
	if profile != nil {
		variants = profile.Queries
	}
	var out []string
	seen := map[string]bool{}
	for _, raw := range append([]string{intent}, variants...) {
		query := normalizeSearchIntent(raw)
		key := literalIntentKey(query)
		if key == "" || seen[key] || !letterAnyRe.MatchString(query) {
			continue
		}
		seen[key] = true
		out = append(out, query)
		if len(out) >= 8 {
			break
		}
	}
	return out
}

func (u *U) postSearchQueries(topic string) []string {
	qs := u.PostSearchCandidates(topic)
	pass, _ := KVUpdate(u.App, u.Ctx, "post_search:pass:v2:"+repeatDigest(u.ID+"\x00"+literalIntentKey(collectorRetrievalQuery(topic, u.CurrentQuery(), true))), 0, func(n int, _ bool) *int { n++; return &n })
	r := DiscoveryRotate(qs, pass-1)
	return r[:min(len(r), u.TInt("post_search_queries"))]
}

// PostSearchYouTube — посты YouTube по запросу или #тегу; без даты пост не берём.
func (u *U) PostSearchYouTube(query string, limit int) []jx.M {
	return u.postSearchYouTube(query, limit, false)
}

var memeCompilationRe = regexp.MustCompile(`(?i)(подборк|сборник|компиляц|нарезк|compilation|meme\s+(?:dump|mix)|memes\s+(?:that|compilation|mix)|try\s+not\s+to\s+laugh)`)

func memeYouTubeAllowed(duration, title string) bool {
	d, err := strconv.ParseFloat(duration, 64)
	return err == nil && d > 0 && d <= 20 && !memeCompilationRe.MatchString(title)
}

func (u *U) postSearchYouTube(query string, limit int, memes bool) []jx.M {
	cache := "youtube"
	if memes {
		cache = "youtube_short_memes_v1"
	}
	return u.postSearchCached(cache, query, func() ([]jx.M, bool, error) {
		hashtag := strings.HasPrefix(query, "#")
		target := "https://www.youtube.com/results?search_query=" + url.QueryEscape(query)
		if hashtag {
			target = "https://www.youtube.com/hashtag/" + url.PathEscape(strings.TrimLeft(query, "#")) + "/shorts"
		}
		rows, err := u.youtubeListRows([]string{"--flat-playlist", "--playlist-end", strconv.Itoa(limit), "--extractor-args", "youtube:lang=ru",
			"--print", "%(id)s|%(channel_id)s|%(duration)s|%(view_count)s|%(thumbnails.-1.url)s|%(title)s", "--", target}, 6)
		if err != nil {
			return nil, true, err
		}
		var ok [][]string
		for _, r := range rows {
			if videoIDRe.MatchString(r[0]) && len(ok) < postSearchDateLookups && (!memes || memeYouTubeAllowed(r[2], r[5])) {
				ok = append(ok, r)
			}
		}
		if len(ok) == 0 {
			return []jx.M{}, true, nil
		}
		short := func(r []string) bool {
			d, err := strconv.Atoi(r[2])
			return hashtag || (err == nil && d <= 60)
		}
		page := func(r []string) string {
			if short(r) {
				return "https://www.youtube.com/shorts/" + r[0]
			}
			return "https://www.youtube.com/watch?v=" + r[0]
		}
		args := []string{"--no-playlist", "--print", "%(id)s|%(timestamp)s|%(channel_id)s", "--"}
		for _, r := range ok {
			args = append(args, page(r))
		}
		dated := u.YtdlpRun(u.Ctx, args, ytdlpListTimeout, false, nil)
		info := map[string][2]string{}
		for _, line := range strings.Split(strings.TrimSpace(dated.Stdout), "\n") {
			p := strings.SplitN(strings.TrimSpace(line), "|", 3)
			if len(p) == 3 && ytChannelIDRe.MatchString(p[2]) {
				if _, err := strconv.ParseInt(p[1], 10, 64); err == nil {
					info[p[0]] = [2]string{p[1], p[2]}
				}
			}
		}
		var posts []jx.M
		for _, r := range ok {
			inf, has := info[r[0]]
			if !has {
				continue
			}
			title := r[5]
			if title == "NA" {
				title = ""
			}
			at, _ := strconv.ParseInt(inf[0], 10, 64)
			views, _ := strconv.ParseInt(r[3], 10, 64)
			p := YouTubePost(r[0], title, r[4], at, views, short(r))
			if d, err := strconv.ParseFloat(r[2], 64); err == nil {
				p["duration"] = d
			}
			markYouTubeLong(p, r[2])
			p["source_key"] = SourceIDFor(PlatformRSS, YouTubeChannelFeedURL(inf[1]))
			p["source_url"] = "https://www.youtube.com/channel/" + inf[1]
			p["found_by"] = "поиск YouTube «" + query + "»"
			posts = append(posts, p)
		}
		return posts, true, nil
	})
}

func (u *U) tgPostSearchAllowed() bool {
	if KV(u.App, u.Ctx, "tg_post_search:pause", int64(0)) > now() {
		return false
	}
	allowed := false
	type hour struct {
		At int64 `json:"at"`
		N  int   `json:"n"`
	}
	KVUpdate(u.App, u.Ctx, "tg_post_search:hour", 2*time.Hour, func(h hour, _ bool) *hour {
		if now()-h.At >= 3600 {
			h = hour{now(), 0}
		}
		if h.N >= u.TInt("tg_post_search_per_hour") {
			return &h
		}
		allowed = true
		h.N++
		return &h
	})
	return allowed
}

// PostSearchIsAd checks only strong advertising evidence. Links, hashtags,
// bot mentions and marketing vocabulary are not independent ad verdicts.
// Ambiguous offers still undergo the mandatory contextual model analysis.
func PostSearchIsAd(p jx.M) bool {
	return PostIsAdvertisement(p)
}

// PostSearchTelegram — поиск постов через аккаунт владельца (хэштег или слова); пост берём со страницы канала.
func (u *U) PostSearchTelegram(query string, limit int) []jx.M {
	if !u.TelegramUserConnected() {
		return nil
	}
	return u.postSearchCached("telegram", query, func() ([]jx.M, bool, error) {
		hashtag := strings.HasPrefix(query, "#")
		paidKey := "tg_post_search:paid:" + u.ID
		if !hashtag && KV(u.App, u.Ctx, paidKey, false) {
			return nil, false, nil
		}
		if !u.tgPostSearchAllowed() {
			limitLogKey := "tg_post_search:limit_log:" + u.ID
			if !KV(u.App, u.Ctx, limitLogKey, false) {
				u.KVSet(u.Ctx, limitLogKey, true, 10*time.Minute)
				u.Log("Поиск постов Telegram временно приостановлен: достигнут лимит или действует FloodWait.")
			}
			return nil, false, nil
		}
		res, err := u.TelegramUserSearchPosts(strings.TrimLeft(query, "#"), hashtag, limit)
		if err != nil {
			return nil, true, err
		}
		if res.FloodWait > 0 {
			u.KVSet(u.Ctx, "tg_post_search:pause", now()+3600, 2*time.Hour)
			u.Log("Поиск постов Telegram: FloodWait — прекращаю до конца часа.")
			return nil, false, nil
		}
		if res.Paid {
			if !hashtag {
				u.KVSet(u.Ctx, paidKey, true, time.Hour)
			}
			u.Log("Поиск постов Telegram «%s»: поиск по словам платный сейчас — пропуск (хэштеги работают).", query)
			return nil, false, nil
		}
		withText := u.TBool("text_posts") && u.TopicFormatOf(u.CurrentTopic()).Media == "optional"
		byChannel := map[string]map[int]bool{}
		var order []string
		for _, p := range res.Posts {
			if !p.HasMedia && !withText {
				continue
			}
			if byChannel[p.Username] == nil {
				byChannel[p.Username] = map[int]bool{}
				order = append(order, p.Username)
			}
			byChannel[p.Username][p.ID] = true
		}
		var posts []jx.M
		for _, username := range order[:min(len(order), tgSearchChannelPages)] {
			ids := byChannel[username]
			maxID := 0
			for id := range ids {
				maxID = max(maxID, id)
			}
			if !IsValidTelegramChannel(username) {
				continue
			}
			page := u.FetchTelegramChannelPage(username, int64(maxID+1))
			if page == "" {
				continue
			}
			src := jx.M{"id": username, "name": SourceDisplayName(PlatformTelegram, username)}
			for _, p := range TelegramPostsFromHTML(page, src, config.TelegramPostsPerChannel, withText, 120) {
				link := jx.Str(p, "url")
				id, _ := strconv.Atoi(link[strings.LastIndex(link, "/")+1:])
				if !ids[id] {
					continue
				}
				p["source_key"] = SourceIDFor(PlatformTelegram, username)
				p["source_url"] = "https://t.me/" + username
				p["found_by"] = "поиск Telegram «" + query + "»"
				posts = append(posts, p)
			}
		}
		return posts, true, nil
	})
}

// PostSearchVK — поиск новостей VK (нужен вход в VK).
func (u *U) PostSearchVK(query string, limit int) []jx.M {
	token := u.VKAccessToken(u.Ctx)
	if token == "" {
		u.Log("Поиск постов VK «%s»: VK не подключён (нужен вход в VK) — пропуск.", query)
		return nil
	}
	if u.Mem != nil {
		key := "vk_capability:" + sha1Short(token, 24) + ":newsfeed.search"
		if _, ok := Mem[string](u.Mem, key); ok {
			return nil
		}
	}
	return u.postSearchCached("vk", query, func() ([]jx.M, bool, error) {
		r, err := u.VKAPI(u.Ctx, "newsfeed.search", url.Values{"q": {query}, "count": {strconv.Itoa(max(1, min(100, limit)))}, "extended": {"0"}}, false)
		if err != nil {
			var apiErr *VKAPIError
			if errors.As(err, &apiErr) && apiErr.Code == 1051 {
				u.Log("Поиск постов VK недоступен для этого типа профиля; остальные источники продолжают работать.")
				return nil, false, nil
			}
			return nil, true, err
		}
		var posts []jx.M
		for _, it := range jx.Maps(r, "items") {
			owner := jx.Int(it, "owner_id")
			if owner == 0 {
				continue
			}
			p := VKWallPost(it, "", "", false, 120)
			if p == nil {
				continue
			}
			domain := "id" + strconv.FormatInt(owner, 10)
			if owner < 0 {
				domain = "club" + strconv.FormatInt(-owner, 10)
			}
			p["source_key"] = SourceIDFor(PlatformVK, domain)
			p["source_url"] = "https://vk.com/" + domain
			p["found_by"] = "поиск VK «" + query + "»"
			posts = append(posts, p)
		}
		return u.VKResolveVideoCovers(u.Ctx, posts), true, nil
	})
}

// PostSearchTikTok — авторы свежих роликов по запросу и их последние ролики.
func (u *U) PostSearchTikTok(query string, limit int) []jx.M {
	if u.TikTokSearchPauseNote(u.Ctx) != "" {
		return nil
	}
	return u.postSearchCached("tiktok", query, func() ([]jx.M, bool, error) {
		var posts []jx.M
		users := u.TikTokSearchVideos(strings.TrimLeft(query, "#"))
		for _, user := range users[:min(len(users), tiktokSearchAuthors)] {
			got, err := u.TikTokFetchPosts(u.Ctx, user, min(limit, 8), "")
			if err != nil {
				continue
			}
			for _, p := range got {
				p["source_key"] = SourceIDFor(PlatformTikTok, user)
				p["source_url"] = "https://www.tiktok.com/@" + user
				p["found_by"] = "поиск TikTok «" + query + "»"
				posts = append(posts, p)
			}
		}
		return posts, true, nil
	})
}

var (
	authorTGRe = regexp.MustCompile(`^https://t\.me/([A-Za-z0-9_]+)$`)
	authorYTRe = regexp.MustCompile(`^https://www\.youtube\.com/channel/(UC[A-Za-z0-9_-]{22})$`)
	authorTTRe = regexp.MustCompile(`^https://www\.tiktok\.com/@([A-Za-z0-9_.]{2,24})$`)
	authorVKRe = regexp.MustCompile(`^https://vk\.com/((?:club|id)\d+)$`)
)

// PostSearchAuthor — автор поста по адресу источника; nil — не понять.
func PostSearchAuthor(p jx.M) *DiscoveryCandidate {
	if feed := jx.Str(p, "public_lemmy_listing"); feed != "" {
		if autopilotLemmyListingIdentity(feed, p) {
			return &DiscoveryCandidate{Platform: PlatformRSS, ID: feed}
		}
		return nil
	}
	if feed := jx.Str(p, "public_rss_listing"); feed != "" && autopilotEditorialFeedIdentity(feed, p) {
		return &DiscoveryCandidate{Platform: PlatformRSS, ID: feed}
	}
	u := jx.Str(p, "source_url")
	if author := jx.Str(p, "source_author_url"); author != "" {
		u = author
	}
	if jx.Bool(p, "public_reddit_listing") && autopilotPublicRedditFeed(u) &&
		redditPostMatchesCommunity(redditSourceName(u), jx.Str(p, "url")) {
		return &DiscoveryCandidate{Platform: PlatformRSS, ID: u}
	}
	if did := autopilotBlueskyProfileDID(u); did != "" {
		return &DiscoveryCandidate{Platform: PlatformRSS, ID: "https://bsky.app/profile/" + did + "/rss"}
	}
	if host, id := osnovaTimelineSource(u); host != "" {
		return &DiscoveryCandidate{Platform: PlatformRSS, ID: osnovaTimelineURL(host, id), Info: jx.M{"title": jx.Str(p, "author_name")}}
	}
	if source := pikabuCommunityURL(u); source != "" {
		return &DiscoveryCandidate{Platform: PlatformRSS, ID: source}
	}
	if user := xProfileName(u); user != "" {
		return &DiscoveryCandidate{Platform: PlatformRSS, ID: "https://x.com/" + user}
	}
	if guild, channel := discordSource(u); guild != "" {
		return &DiscoveryCandidate{Platform: PlatformRSS, ID: "https://discord.com/channels/" + guild + "/" + channel}
	}
	if user := threadsProfileName(u); user != "" {
		return &DiscoveryCandidate{Platform: PlatformRSS, ID: "https://www.threads.net/@" + user}
	}
	if user := instagramProfileName(u); user != "" {
		return &DiscoveryCandidate{Platform: PlatformRSS, ID: "https://www.instagram.com/" + user + "/"}
	}
	if id := facebookPageID(u); id != "" {
		return &DiscoveryCandidate{Platform: PlatformRSS, ID: "https://www.facebook.com/" + id}
	}
	if id := dzenChannelID(u); id != "" {
		return &DiscoveryCandidate{Platform: PlatformRSS, ID: "https://dzen.ru/id/" + id}
	}
	if strings.HasPrefix(jx.Str(p, "source_key"), "rutube:") {
		if id := RutubeChannelID(u); id != "" {
			return &DiscoveryCandidate{Platform: PlatformRSS, ID: "https://rutube.ru/channel/" + id + "/", Info: jx.M{"title": jx.Str(p, "author_name")}}
		}
	}
	// Lemmy publishes an RSS feed for each community. Keep the original host:
	// community IDs are local to an instance and are not globally unique.
	if strings.HasPrefix(jx.Str(p, "source_key"), "lemmy:") {
		if parsed, err := url.Parse(u); err == nil && parsed.Scheme == "https" && parsed.Hostname() != "" && parsed.User == nil {
			parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
			if len(parts) == 2 && parts[0] == "c" && parts[1] != "" {
				parsed.Path = "/feeds/c/" + parts[1] + ".xml"
				parsed.RawPath, parsed.RawQuery, parsed.Fragment = "", "", ""
				return &DiscoveryCandidate{Platform: PlatformRSS, ID: parsed.String()}
			}
		}
	}
	// Mastodon exposes an RSS feed at the public profile URL plus .rss.
	if strings.HasPrefix(jx.Str(p, "source_key"), "mastodon:") {
		if parsed, err := url.Parse(u); err == nil && parsed.Scheme == "https" && parsed.Hostname() != "" && parsed.User == nil {
			parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
			if len(parts) == 1 && strings.HasPrefix(parts[0], "@") && len(parts[0]) > 1 {
				parsed.Path = "/" + parts[0] + ".rss"
				parsed.RawPath, parsed.RawQuery, parsed.Fragment = "", "", ""
				return &DiscoveryCandidate{Platform: PlatformRSS, ID: parsed.String()}
			}
		}
	}
	if parsed, err := url.Parse(u); err == nil && parsed.Scheme == "https" && parsed.User == nil && parsed.Port() == "" &&
		parsed.RawQuery == "" && parsed.Fragment == "" && (parsed.Host == "ok.ru" || parsed.Host == "www.ok.ru" || parsed.Host == "m.ok.ru") {
		parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
		if len(parts) == 2 && parts[0] == "group" && IsValidOKGroup(parts[1]) {
			return &DiscoveryCandidate{Platform: PlatformOK, ID: parts[1]}
		}
	}
	if m := authorTGRe.FindStringSubmatch(u); m != nil {
		return &DiscoveryCandidate{Platform: PlatformTelegram, ID: m[1]}
	}
	if m := authorYTRe.FindStringSubmatch(u); m != nil {
		return &DiscoveryCandidate{Platform: PlatformRSS, ID: YouTubeChannelFeedURL(m[1])}
	}
	if m := authorTTRe.FindStringSubmatch(u); m != nil {
		return &DiscoveryCandidate{Platform: PlatformTikTok, ID: m[1]}
	}
	if m := authorVKRe.FindStringSubmatch(u); m != nil {
		return &DiscoveryCandidate{Platform: PlatformVK, ID: m[1]}
	}
	return nil
}

// PostSearchSuggest — пост прошёл анализ и найден поиском: его автор — в отложенные подбора темы.
func (u *U) PostSearchSuggest(item jx.M, topic string) {
	if jx.Str(item, "found_by") == "" {
		return
	}
	a := PostSearchAuthor(item)
	if a == nil {
		return
	}
	if skip, _ := u.RegistrySkip(SourceIDFor(a.Platform, a.ID), topic); skip {
		return
	}
	link := jx.Str(item, "url")
	if link == "" {
		link = jx.Str(item, "source_url")
	}
	a.Origin = "пост прошёл отбор: " + link
	u.suggestAutopilotSource(topic, *a)
}

type PostSearchResult struct {
	By      map[string][]jx.M
	Done    map[string]int
	Queries []string
}

// Select only enabled built-in routes. Ordinary collection no longer
// serializes Telegram and VK behind slow YouTube date extraction.
func ordinaryPostSearchBackends(enabled func(string) bool, memes bool) []SearchBackend {
	var selected []SearchBackend
	for _, b := range searchBackends() {
		switch b.Name {
		case "YouTube", "Telegram", "VK":
		default:
			continue
		}
		if !enabled(b.Tunable) {
			continue
		}
		b.Terms = func(p QueryPlan) []string { return p.RU }
		if b.Name == "YouTube" && memes {
			b.Search = func(u *U, q string, _ int) ([]jx.M, bool, error) {
				return u.postSearchYouTube(q, PostSearchLimit, true), false, nil
			}
		}
		selected = append(selected, b)
	}
	return selected
}

// PostSearchCollect uses one deadline for all independent built-in routes.
func (u *U) PostSearchCollect(topic string) PostSearchResult {
	res := PostSearchResult{By: map[string][]jx.M{PlatformTelegram: {}, PlatformRSS: {}, PlatformVK: {}}, Done: map[string]int{"youtube": 0, "telegram": 0, "vk": 0}}
	backends := ordinaryPostSearchBackends(u.TBool, !u.openProfilesEnabled() && TopicNorm(topic) == TopicNorm(config.DefaultTopic))
	if len(backends) == 0 || !u.Alive() {
		return res
	}
	res.Queries = u.postSearchQueries(topic)
	got, _, _, completed := u.searchEngineRunBackendsWithLimit(QueryPlan{RU: res.Queries}, 0, postSearchSeconds*time.Second, backends, len(res.Queries),
		func(worker *U, b SearchBackend, q string, page int) ([]jx.M, string) {
			// Each built-in adapter already manages its own cache and quota.
			posts, _, err := b.Search(worker, q, page)
			return posts, searchBackendResultStatus(b.Name, posts, err)
		})
	for name, n := range completed {
		res.Done[strings.ToLower(name)] = n
	}
	// Native search candidates still undergo the full collector judgment.
	// Keep a bounded fallback even if their text uses different wording.
	res.By = rankQuerySearch(got, QueryPlan{RU: res.Queries}, u.TInt("content_max_age"),
		func(item jx.M) bool { return u.UAItemBlocked(item) != "" }, true)
	return res
}
