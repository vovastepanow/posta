package posta

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	proxycore "posta/internal/proxy"
)

const (
	HTTPUA    = "Posta/1.0"
	BrowserUA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0 Safari/537.36"
)

var defaultClient = &http.Client{
	Timeout: 15 * time.Second,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("слишком много перенаправлений")
		}
		return nil
	},
}

// The direct client never inherits a process-wide proxy from the environment.
func (a *App) proxyClient() *http.Client {return a.roleHTTPClient(proxycore.Scraper,"")}

func (a *App) roleHTTPClient(role proxycore.Role,platform string) *http.Client {
	c := *defaultClient
	direct := http.DefaultTransport
	reused:=false
	if a.HTTP!=nil {
		if tr,ok:=a.HTTP.Transport.(proxyRoundTripper);ok{direct=tr.direct;reused=true}
	}
	if !reused {
		if tr,ok:=direct.(*http.Transport);ok {
			clone:=tr.Clone();clone.Proxy=nil;clone.DisableCompression=false
			direct=clone
		}
	}
	if role==proxycore.Media{direct=proxyPublicTransport()}
	c.Transport = a.Proxies.WrapRole(direct,nil,role,platform,false)
	return &c
}

func (a *App) httpClient() *http.Client {
	if a.HTTP!=nil{return a.HTTP}
	if a.Proxies!=nil{return a.proxyClient()}
	return defaultClient
}

func (a *App) directHTTPClient() *http.Client {return a.roleHTTPClient(proxycore.Direct,"")}

func (a *App) scraperHTTPClient(raw string) *http.Client {
	if a.Proxies==nil{return a.httpClient()}
	u,_:=url.Parse(raw)
	scope:=a.Proxies.scope(u)
	if scope==""{return a.directHTTPClient()}
	if proxyMediaURL(u){return a.mediaHTTPClient(raw)}
	return a.roleHTTPClient(proxycore.Scraper,scope)
}

func (a *App) mediaHTTPClient(raw string) *http.Client {
	u,_:=url.Parse(raw)
	return a.roleHTTPClient(proxycore.Media,a.Proxies.scope(u))
}

// HTTPMediaGet uses the protected public fetch path and the media pool.
func(a *App) HTTPMediaGet(raw string,timeout time.Duration)[]byte {
	r:=rssGetRedirects(raw,FetchOpts{Media:true,MaxBytes:64<<20,Timeout:timeout},a.FetchPublic)
	if !r.OK{return nil};return r.Bytes
}

// HTTPGet — тело ответа 2xx или nil (бывший http_get: 15 с, до трёх перенаправлений).
func (a *App) HTTPGet(raw string, timeout time.Duration) []byte {
	b, _, _ := a.HTTPGetStatus(raw, timeout, nil)
	return b
}

// HTTPGetStatus — тело, код ответа и ошибка; headers — дополнительные заголовки.
func (a *App) HTTPGetStatus(raw string, timeout time.Duration, headers map[string]string) ([]byte, int, error) {
	if timeout == 0 {
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(a.ctxOrBg(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(proxycore.WithScraperResponseLimit(ctx, 64<<20), "GET", raw, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", HTTPUA)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := a.scraperHTTPClient(raw).Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (64<<20)+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if len(body) > 64<<20 {
		return nil, resp.StatusCode, proxycore.ErrResponseTooLarge
	}
	return body, resp.StatusCode, nil
}

func (a *App) ctxOrBg() context.Context {
	if a.ctx != nil {
		return a.ctx
	}
	return context.Background()
}

// HTTPGetJSON — JSON-объект или nil.
func (a *App) HTTPGetJSON(raw string, timeout time.Duration, dest any) bool {
	b := a.HTTPGet(raw, timeout)
	return b != nil && json.Unmarshal(b, dest) == nil
}

// HTTPPost — POST с телом; contentType пустой — form-urlencoded.
func (a *App) HTTPPost(raw string, body []byte, contentType string, headers map[string]string, timeout time.Duration) ([]byte, int, error) {
	if timeout == 0 {
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(a.ctxOrBg(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(proxycore.WithScraperResponseLimit(ctx, 32<<20), "POST", raw, strings.NewReader(string(body)))
	if err != nil {
		return nil, 0, err
	}
	if contentType == "" {
		contentType = "application/x-www-form-urlencoded"
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("User-Agent", HTTPUA)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := a.scraperHTTPClient(raw).Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, (32<<20)+1))
	if len(b) > 32<<20 {
		return nil, resp.StatusCode, proxycore.ErrResponseTooLarge
	}
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return b, resp.StatusCode, nil
}

// HTTPPostJSON — POST JSON и разбор ответа в dest.
func (a *App) HTTPPostJSON(raw string, payload any, timeout time.Duration, dest any) (int, error) {
	body, _ := json.Marshal(payload)
	b, status, err := a.HTTPPost(raw, body, "application/json", nil, timeout)
	if err != nil {
		return status, err
	}
	if dest != nil {
		json.Unmarshal(b, dest)
	}
	return status, nil
}

// ---- Публичные адреса (защита от обращений во внутреннюю сеть) ----

func publicIP(ip net.IP) bool {
	return ip != nil && !ip.IsLoopback() && !ip.IsPrivate() && !ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast() &&
		!ip.IsUnspecified() && !ip.IsMulticast() && !ip.IsInterfaceLocalMulticast() && ip.To4() != nil &&
		!(ip[len(ip)-4] == 100 && ip[len(ip)-3]&0xC0 == 64) // 100.64.0.0/10
}

// publicResolve проверяет ссылку: только http(s) на стандартном порту и публичные IPv4. Возвращает адрес для подключения.
func publicResolve(raw string) (*url.URL, string, error) {
	return publicResolveWithLookup(raw, lookupPublicHost)
}

func publicResolveWithLookup(raw string, lookup func(string) ([]net.IP, error)) (*url.URL, string, error) {
	u, addresses, err := publicResolveAddresses(raw, lookup)
	if err != nil {
		return nil, "", err
	}
	return u, addresses[0], nil
}

// Validate the entire IPv4 answer before dialing any address. Fail over
// only within this pinned DNS answer, never to an unchecked resolver result.
func publicResolveAddresses(raw string, lookup func(string) ([]net.IP, error)) (*url.URL, []string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return nil, nil, Bad("Укажите прямую публичную ссылку на изображение.")
	}
	port := u.Port()
	std := map[string]string{"http": "80", "https": "443"}[u.Scheme]
	if port != "" && port != std {
		return nil, nil, Bad("Ссылка должна использовать стандартный порт HTTP или HTTPS.")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if ip := net.ParseIP(host); ip != nil {
		if !publicIP(ip) {
			return nil, nil, Bad("Ссылка должна вести на публичный IPv4-адрес или домен.")
		}
		return u, []string{net.JoinHostPort(ip.String(), std)}, nil
	}
	ips, err := lookup(host)
	if err != nil || len(ips) == 0 {
		return nil, nil, Bad("Не удалось найти адрес сайта из ссылки.")
	}
	var addresses []string
	seen := map[string]bool{}
	for _, ip := range ips {
		if ip.To4() == nil {
			continue
		}
		if !publicIP(ip) {
			return nil, nil, Bad("Ссылка ведёт на непубличный адрес.")
		}
		address := net.JoinHostPort(ip.String(), std)
		if !seen[address] {
			seen[address] = true
			addresses = append(addresses, address)
		}
	}
	if len(addresses) == 0 {
		return nil, nil, Bad("Ссылка ведёт на непубличный адрес.")
	}
	return u, addresses[:min(len(addresses), 4)], nil
}

// TCP connection failures are not HTTP rate limits or permission failures.
// Retry the other validated addresses within the original request deadline.
func dialPublicAddresses(ctx context.Context, addresses []string, dial func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	var lastErr error
	for _, address := range addresses {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		timeout := 3*time.Second
		if len(addresses) == 1 {
			timeout = 8*time.Second
		}
		attempt, cancel := context.WithTimeout(ctx, timeout)
		conn, err := dial(attempt, "tcp4", address)
		cancel()
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("no validated public addresses")
	}
	return nil, lastErr
}

// A fallback is opt-in because directing DNS queries outside the configured
// resolver can disclose hostnames, including while a VPN is active. It never
// changes system settings and resolved addresses still pass publicIP checks.
func lookupPublicHost(host string) ([]net.IP, error) {
	return lookupPublicHostWith(host, os.Getenv("POSTA_PUBLIC_DNS_FALLBACK"), net.LookupIP, lookupPublicFallbackDNS)
}

func lookupPublicHostWith(host, server string, primary func(string) ([]net.IP, error), fallback func(string, net.IP) ([]net.IP, error)) ([]net.IP, error) {
	ips, err := primary(host)
	if err == nil {
		for _, ip := range ips {
			if ip.To4() != nil {
				return ips, nil
			}
		}
	}
	ip := net.ParseIP(strings.TrimSpace(server))
	if ip == nil || ip.To4() == nil || ip.IsUnspecified() || ip.IsMulticast() {
		return nil, err
	}
	return fallback(host, ip)
}

func lookupPublicFallbackDNS(host string, ip net.IP) ([]net.IP, error) {
	resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(ip.String(), "53"))
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	return resolver.LookupIP(ctx, "ip4", host)
}

type FetchResult struct {
	OK           bool
	Bytes        []byte
	Type         string
	Error        string
	TooBig       bool
	Status       int
	Location     string
	LastModified string
	RetryAfter   string
}

type FetchOpts struct {
	Media bool // images, videos, audio, downloadable documents
	Direct bool // official authenticated publication
	Platform string // original platform across public redirect hops
	MaxBytes  int64
	Dest      string // путь файла: тело пишется в него, а не в память
	Timeout   time.Duration
	UserAgent string
	Headers   map[string]string
	Method    string
	Body      string
}

// fetchFailure describes only information actually returned by the request.
func fetchFailure(r FetchResult) string {
	var parts []string
	if r.Status > 0 {
		parts = append(parts, fmt.Sprintf("HTTP %d", r.Status))
	}
	if r.Error != "" {
		parts = append(parts, r.Error)
	}
	if r.TooBig {
		parts = append(parts, "ответ превышает допустимый размер")
	}
	if r.Status >= 200 && r.Status < 300 && r.Error == "" && !r.TooBig && !r.OK {
		parts = append(parts, "пустое тело ответа")
	}
	if len(parts) == 0 {
		return "пустой ответ (HTTP-ответ не получен)"
	}
	return strings.Join(parts, ": ")
}

// FetchPublic скачивает публичный файл без перенаправлений и не больше MaxBytes, подключаясь к проверенному адресу.
func (a *App) FetchPublic(raw string, o FetchOpts) (FetchResult, error) {
	return a.fetchPublicContext(a.ctxOrBg(), raw, o)
}

// FetchPublic from a user operation is cancelled with the operation, including
// when a leased discovery worker loses ownership.
// Public autopilot fetches share one in-flight slot per site, even across
// separate topic workers. A site's 429 temporarily closes only that site.
type autopilotSiteGate struct {
	mu sync.Mutex
	retryAt time.Time
}
var autopilotSites sync.Map

func autopilotSiteRetryDelay(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil && seconds >= 0 {
		return min(max(time.Duration(seconds)*time.Second, time.Minute), 24*time.Hour)
	}
	if date, err := http.ParseTime(value); err == nil {
		return min(max(date.Sub(now), time.Minute), 24*time.Hour)
	}
	return time.Minute
}

func (u *U) FetchPublic(raw string, o FetchOpts) (FetchResult, error) {
	ctx := u.Ctx
	if ctx == nil {
		ctx = u.App.ctxOrBg()
	}
	if _, leased := ctx.Value(autopilotLeaseContextKey{}).(*autopilotJob); leased {
		gate, ok := ctx.Value(autopilotNetworkGateKey{}).(func(context.Context) error)
		if !ok || gate == nil {
			return FetchResult{}, errors.New("autopilot fetch budget unavailable")
		}
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Hostname() == "" {
			return FetchResult{}, errors.New("invalid autopilot fetch URL")
		}
		site := strings.ToLower(parsed.Hostname())
		entry, _ := autopilotSites.LoadOrStore(site, &autopilotSiteGate{})
		limiter := entry.(*autopilotSiteGate)
		limiter.mu.Lock()
		defer limiter.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return FetchResult{}, err
		}
		if time.Now().Before(limiter.retryAt) {
			return FetchResult{Status: http.StatusTooManyRequests, RetryAfter: limiter.retryAt.UTC().Format(http.TimeFormat)}, nil
		}
		if err := gate(ctx); err != nil {
			return FetchResult{}, err
		}
		result, err := u.App.fetchPublicContext(ctx, raw, o)
		if err == nil && (result.Status == http.StatusTooManyRequests || result.Status == http.StatusServiceUnavailable) {
			limiter.retryAt = time.Now().Add(autopilotSiteRetryDelay(result.RetryAfter, time.Now()))
		}
		return result, err
	}
	return u.App.fetchPublicContext(ctx, raw, o)
}

func (a *App) fetchPublicContext(parent context.Context, raw string, o FetchOpts) (FetchResult, error) {
	if err := parent.Err(); err != nil {
		return FetchResult{}, err
	}
	u, addresses, err := publicResolveAddresses(raw, lookupPublicHost)
	if err != nil {
		return FetchResult{}, err
	}
	if o.Timeout == 0 {
		o.Timeout = 20 * time.Second
	}
	if o.UserAgent == "" {
		o.UserAgent = HTTPUA
	}
	dialer := &net.Dialer{Timeout: 8 * time.Second}
	direct := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialPublicAddresses(ctx, addresses, dialer.DialContext)
		},
		TLSHandshakeTimeout: 8 * time.Second,
	}
	defer direct.CloseIdleConnections()
	role:=proxycore.Scraper
	if o.Media||o.Dest!=""||proxyMediaURL(u){role=proxycore.Media}
	if o.Direct{role=proxycore.Direct}
	platform:=o.Platform
	client := &http.Client{
		Timeout: o.Timeout,
		Transport: a.Proxies.WrapRole(direct, addresses,role,platform,false),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	ctx, cancel := context.WithTimeout(parent, o.Timeout)
	defer cancel()
	method := o.Method
	if method == "" {
		method = http.MethodGet
	}
	if role == proxycore.Scraper {
		ctx = proxycore.WithScraperResponseLimit(ctx, o.MaxBytes)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), strings.NewReader(o.Body))
	if err != nil {
		return FetchResult{}, err
	}
	req.Header.Set("User-Agent", o.UserAgent)
	for k, v := range o.Headers {
		req.Header.Set(k, v)
	}
	r := FetchResult{}
	resp, err := client.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			r.Error = urlErr.Err.Error()
		} else {
			r.Error = err.Error()
		}
		return r, nil
	}
	defer resp.Body.Close()
	r.Status, r.Type = resp.StatusCode, strings.ToLower(resp.Header.Get("Content-Type"))
	r.Location, r.LastModified = resp.Header.Get("Location"), resp.Header.Get("Last-Modified")
	r.RetryAfter = resp.Header.Get("Retry-After")
	// The caller needs redirect and retry headers, not the response bodies.
	switch r.Status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect,
		http.StatusNotModified, http.StatusTooManyRequests, http.StatusServiceUnavailable:
		return r, nil
	}
	limited := io.LimitReader(resp.Body, o.MaxBytes+1)
	var size int64
	if o.Dest != "" {
		f, err := os.Create(o.Dest)
		if err != nil {
			return r, Bad("Не удалось сохранить файл во временную папку.")
		}
		size, err = io.Copy(f, limited)
		f.Close()
		if err != nil {
			r.Error = err.Error()
		}
	} else {
		r.Bytes, err = io.ReadAll(limited)
		size = int64(len(r.Bytes))
		if err != nil {
			r.Error = err.Error()
		}
	}
	r.TooBig = size > o.MaxBytes
	if r.TooBig {
		r.Bytes = nil
	}
	r.OK = r.Error == "" && !r.TooBig && r.Status >= 200 && r.Status < 300 && size > 0
	if !r.OK && o.Dest != "" {
		os.Remove(o.Dest)
	}
	return r, nil
}

// FetchPublicImage — картинка по прямой ссылке.
func (a *App) FetchPublicImage(raw string) ([]byte, error) {
	return fetchPublicImage(raw, a.FetchPublic)
}

func (u *U) FetchPublicImage(raw string) ([]byte, error) {
	return fetchPublicImage(raw, u.FetchPublic)
}

func fetchPublicImage(raw string, fetch func(string, FetchOpts) (FetchResult, error)) ([]byte, error) {
	r, err := fetch(raw, FetchOpts{Media:true,MaxBytes: 10 << 20})
	if err != nil {
		return nil, err
	}
	if !r.OK || !strings.HasPrefix(r.Type, "image/") {
		if r.Error != "" {
			return nil, Bad("Не удалось скачать изображение: %s", r.Error)
		}
		return nil, Bad("Ссылка должна вести прямо на файл изображения, без страницы или редиректа.")
	}
	return r.Bytes, nil
}

// Extension is a safety net, not the primary media routing mechanism.
func proxyMediaURL(u *url.URL)bool{
	if u==nil{return false}
	p:=strings.ToLower(u.Path)
	for _,suffix:=range []string{".jpg",".jpeg",".png",".webp",".gif",".avif",".svg",".mp4",".webm",".mov",".m4v",".m3u8",".mpd",".ts",".m4s",".mp3",".ogg",".opus",".wav",".aac",".flac",".pdf",".zip"}{
		if strings.HasSuffix(p,suffix){return true}
	}
	return false
}

// ---- Вежливость: не чаще одного запроса за gap к хосту (в процессе — общий счётчик) ----

var throttle = struct {
	sync.Mutex
	next map[string]time.Time
}{next: map[string]time.Time{}}

func HostThrottle(host string, gap time.Duration) {
	host = strings.ToLower(host)
	throttle.Lock()
	at := throttle.next[host]
	t := time.Now()
	if at.Before(t) {
		at = t
	}
	throttle.next[host] = at.Add(gap)
	throttle.Unlock()
	if d := time.Until(at); d > 0 {
		time.Sleep(d)
	}
}
