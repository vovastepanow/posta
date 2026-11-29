package posta

import (
	"html"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"posta/internal/jx"
)

var SourceNamePrefixes = map[string]string{PlatformTelegram: "Telegram | ", PlatformVK: "ВКонтакте | ", PlatformRSS: "RSS | ", PlatformOK: "Одноклассники | ",
	PlatformTikTok: "TikTok | ", Platform4chan: "4chan | "}

var trustedSourceHosts = []string{"2ch.hk", "t.me", "vk.com", "vkvideo.ru", "www.vkvideo.ru", "ok.ru", "www.tiktok.com", "www.youtube.com", "youtube.com", "rutube.ru", "www.rutube.ru", "9gag.com", "joyreactor.cc", "x.com", "boards.4chan.org"}

const EmptyPostText = "Пост без текста"

var NoTextPlaceholders = []string{EmptyPostText, "Текст к посту отсутствует"}

// PostCaptionClean — текст поста без заглушек.
func PostCaptionClean(text string) string {
	t := strings.TrimSpace(text)
	if contains(NoTextPlaceholders, t) {
		return ""
	}
	return t
}

var telegramReservedPaths = []string{"joinchat", "addlist", "addstickers", "addemoji", "addtheme", "setlanguage", "share", "proxy", "socks", "boost", "contact", "login", "premium", "username", "telegram", "durov", "iv"}

var tagRe = regexp.MustCompile(`(?s)<[^>]*>`)

// CleanHTMLText — текст без тегов и сущностей, пробелы схлопнуты.
func CleanHTMLText(raw string) string {
	return collapseSpaces(html.UnescapeString(tagRe.ReplaceAllString(raw, "")))
}

func htmlAttr(v string) string { return html.UnescapeString(v) }

var (
	dvachBoardRe = regexp.MustCompile(`(?i)^[a-z0-9_-]{1,30}$`)
	dvachIDRe    = regexp.MustCompile(`^[0-9]{1,20}$`)
	tgChannelRe  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{4,31}$`)
	vkDomainRe   = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
)

func IsValidDvachBoard(b string) bool      { return dvachBoardRe.MatchString(b) }
func IsValidDvachID(id string) bool        { return dvachIDRe.MatchString(id) }
func IsValidTelegramChannel(c string) bool { return tgChannelRe.MatchString(c) }
func IsValidVKDomain(d string) bool        { return vkDomainRe.MatchString(d) }

func IsValidRSSURL(raw string) bool {
	if len(raw) > 500 || !strings.HasPrefix(raw, "https://") {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Host != ""
}

func IsValidSourceID(platform, id string) bool {
	switch platform {
	case PlatformTelegram:
		return IsValidTelegramChannel(id)
	case PlatformVK:
		return IsValidVKDomain(id)
	case PlatformRSS:
		return IsValidRSSURL(id)
	case PlatformOK:
		return IsValidOKGroup(id)
	case PlatformTikTok:
		return IsValidTikTokUser(id)
	}
	return false
}

// SourceIDFor — ключ источника «telegram:имя».
func SourceIDFor(platform, id string) string {
	if platform == PlatformRSS {
		if feed, ok := canonicalYouTubeFeed(id); ok {
			return "rss:" + feed
		}
	}
	prefix := "source:"
	switch platform {
	case PlatformTelegram:
		prefix = "telegram:"
	case PlatformVK:
		prefix = "vk:"
	case PlatformRSS:
		prefix = "rss:"
	case PlatformOK:
		prefix = "ok:"
	case PlatformTikTok:
		prefix = "tiktok:"
	}
	return prefix + strings.ToLower(id)
}

func SourceDisplayName(platform, name string) string { return SourceNamePrefixes[platform] + name }

func IsTrustedSourceURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && contains(trustedSourceHosts, strings.ToLower(u.Host))
}

func DvachPostURL(board, thread, post string) string {
	return "https://2ch.hk/" + url.PathEscape(board) + "/res/" + url.PathEscape(thread) + ".html#" + url.PathEscape(post)
}

// ContentPlatform — площадка записи по префиксу source.
func ContentPlatform(item jx.M) string {
	src := jx.Str(item, "source")
	for p, prefix := range SourceNamePrefixes {
		if strings.HasPrefix(src, prefix) {
			return p
		}
	}
	return PlatformDvach
}

func FormatSubscribers(n int64) string {
	switch {
	case n >= 1_000_000:
		return trimFloat(math.Round(float64(n)/100_000)/10) + "M"
	case n >= 1000:
		return trimFloat(math.Round(float64(n)/100)/10) + "K"
	}
	return strconv.FormatInt(n, 10)
}

func trimFloat(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// Median — медиана; nil — пусто.
func Median(values []float64) *float64 {
	if len(values) == 0 {
		return nil
	}
	v := append([]float64{}, values...)
	sort.Float64s(v)
	n := len(v)
	m := v[n/2]
	if n%2 == 0 {
		m = (v[n/2-1] + v[n/2]) / 2
	}
	return &m
}
