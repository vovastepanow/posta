package posta

import (
	"net/url"
	"strings"
	"time"
)

// RSSGet — загрузка с переходами по перенаправлениям (до 3); каждый адрес проверяется FetchPublic.
func (a *App) RSSGet(raw string, maxBytes int64, timeout time.Duration, ua string) FetchResultURL {
	return rssGetRedirects(raw, FetchOpts{MaxBytes: maxBytes, Timeout: timeout, UserAgent: ua}, a.FetchPublic)
}

// RSSGet preserves the caller's cancellation and applies the autopilot
// fetch budget (when present) to every redirect hop.
func (u *U) RSSGet(raw string, maxBytes int64, timeout time.Duration, ua string) FetchResultURL {
	if u.Ctx == nil {
		return u.App.RSSGet(raw, maxBytes, timeout, ua)
	}
	return rssGetRedirects(raw, FetchOpts{MaxBytes: maxBytes, Timeout: timeout, UserAgent: ua}, u.FetchPublic)
}

func rssGetRedirects(raw string, opts FetchOpts, fetch func(string, FetchOpts) (FetchResult, error)) FetchResultURL {
	if opts.Platform=="" {u,_:=url.Parse(raw);opts.Platform=proxyPlatform(u)}
	for hop := 0; hop <= 3; hop++ {
		r, err := fetch(raw, opts)
		if err != nil {
			return FetchResultURL{FetchResult: FetchResult{Error: err.Error()}, URL: raw}
		}
		switch r.Status {
		case 301, 302, 303, 307, 308:
			if r.Location != "" {
				raw = RSSAbsoluteURL(raw, r.Location)
				continue
			}
		}
		return FetchResultURL{FetchResult: r, URL: raw}
	}
	return FetchResultURL{FetchResult: FetchResult{Error: "слишком много перенаправлений"}, URL: raw}
}

// RSSAbsoluteURL — адрес href относительно страницы base.
func RSSAbsoluteURL(base, href string) string {
	href = htmlAttr(strings.TrimSpace(href))
	if strings.HasPrefix(strings.ToLower(href), "http://") || strings.HasPrefix(strings.ToLower(href), "https://") {
		return href
	}
	b, err := url.Parse(base)
	if err != nil {
		return href
	}
	r, err := b.Parse(href)
	if err != nil {
		return href
	}
	return r.String()
}
