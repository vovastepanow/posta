// Package web — HTTP: тот же JSON API, что был у index.php (?action=…), статика интерфейса и медиа.
package web

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"posta/internal/config"
	"posta/internal/jx"
	"posta/internal/posta"
	proxycore "posta/internal/proxy"
)

type Server struct {
	A *posta.App
}

// Ctx — один запрос API.
type Ctx struct {
	W      http.ResponseWriter
	R      *http.Request
	A      *posta.App
	U      *posta.U
	In     jx.M
	SID    string
	Guest  bool
	Action string
	done   bool
}

// Resp — ответ с кодом, отличным от 200.
type Resp struct {
	Status int
	Body   any
}

type handler struct {
	post bool
	fn   func(c *Ctx) (any, error)
	// noUser — не нужен вошедший пользователь (вход, проверка доступа)
	noUser bool
}

var routes = map[string]handler{}

func get(name string, fn func(c *Ctx) (any, error))  { routes[name] = handler{fn: fn} }
func post(name string, fn func(c *Ctx) (any, error)) { routes[name] = handler{post: true, fn: fn} }

func ok(extra jx.M) jx.M {
	out := jx.M{"status": "success"}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func fail(status int, msg string) error { return &posta.Error{Status: status, Msg: msg} }

func (c *Ctx) Q(k string) string { return c.R.URL.Query().Get(k) }

func (c *Ctx) Str(k string) string { return jx.Str(c.In, k) }

func New(a *posta.App) *Server { return &Server{A: a} }

// Handler — сайт целиком: API, медиа, страницы и статика из web/.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	cfg := s.A.Cfg
	revision := runningBuildRevision()
	mux.HandleFunc("/server-version", publicServerVersion(revision))
	// Temporary one-time provisioning. Never create a replacement private key
	// when the encrypted bundle is already committed.
	if cfg.PublicURL == "https://posta.rocks" && !cfg.Dev && proxyImportExternalDataDir(cfg.Root, cfg.DataDir) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		imported, err := s.importEncryptedProxies(ctx)
		quotaReady := false
		if imported && err == nil {
			quotaReady = s.ensureProvisionedProxyQuota(ctx) == nil
			if !quotaReady {
				log.Print("Provisioned proxy traffic quota not configured")
			}
		}
		cancel()
		if err != nil {
			log.Print("Encrypted proxy import incomplete; existing service remains active")
		}
		mux.HandleFunc("/proxy-import-key", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Robots-Tag", "noindex, nofollow")
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.Header().Set("Allow", "GET, HEAD")
				http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
				return
			}
			writeJSON(w, http.StatusOK, jx.M{"version": 1, "imported": imported && err == nil, "quota_ready": quotaReady})
		})
	}
	mux.HandleFunc("/index.php", s.api)
	mux.HandleFunc("/api", s.api)
	mux.HandleFunc("/api/admin/proxies",s.proxyREST)
	mux.HandleFunc("/api/admin/proxies/",s.proxyREST)
	mux.HandleFunc("/auth/vk/callback", s.vkCallbackRoute)
	mux.HandleFunc("/delivery-media/", s.A.ServeDeliveryMedia)
	mux.HandleFunc("/max-bot/webhook", s.maxBotWebhook)
	if cfg.Dev && !strings.HasPrefix(strings.ToLower(cfg.PublicURL), "https://") {
		// режим разработки: войти в браузере без кук (headless-проверки) — только на 127.0.0.1
		mux.HandleFunc("/dev-login", func(w http.ResponseWriter, r *http.Request) {
			if !localNoAuthRequest(r) {
				http.NotFound(w, r)
				return
			}
			to := r.URL.Query().Get("to")
			if !strings.HasPrefix(to, "/") || strings.HasPrefix(to, "//") || strings.ContainsAny(to, "\\\r\n") {
				to = "/"
			}
			http.SetCookie(w, &http.Cookie{Name: config.SessionCookie, Value: r.URL.Query().Get("sid"), Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode})
			http.Redirect(w, r, to, http.StatusFound)
		})
	}
	mediaURL := "/" + strings.Trim(cfg.MediaURL, "/") + "/"
	mux.Handle(mediaURL, http.StripPrefix(mediaURL, s.cachedMedia()))
	web := filepath.Join(cfg.Root, "web")
	if _, err := os.Stat(web); err != nil {
		web = cfg.Root // до переезда интерфейса в web/: index.html, js/, css/ лежат в корне
	}
	mux.Handle("/", staticSite(web))
	var h http.Handler = mux
	if base := strings.TrimRight(cfg.BasePath, "/"); base != "" {
		h = http.StripPrefix(base, mux)
	}
	return securityHeaders(withBuildRevision(canonicalHost(h, cfg.PublicURL), revision))
}

// Redirect only the known www alias of the configured public HTTPS host.
// Never derive the destination from the client's Host or forwarded headers.
func canonicalHost(h http.Handler, publicURL string) http.Handler {
	u, err := url.Parse(publicURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.HasPrefix(strings.ToLower(u.Hostname()), "www.") {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.EqualFold(host, "www."+u.Hostname()) {
			dest := url.URL{Scheme: "https", Host: u.Host, Path: r.URL.Path, RawPath: r.URL.RawPath, RawQuery: r.URL.RawQuery}
			http.Redirect(w, r, dest.String(), http.StatusMovedPermanently)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// Keep temporary provisioning keys outside the Git working tree.
func proxyImportExternalDataDir(root, dataDir string) bool {
	if !filepath.IsAbs(root) || !filepath.IsAbs(dataDir) {
		return false
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	dataDir, err = filepath.EvalSymlinks(dataDir)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, dataDir)
	return err == nil && (rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}

// proxyImportPublicKey creates a server-local private key once. Only its
// public component is exposed; there is no remote write or import endpoint.
func proxyImportPublicKey(dataDir string) (http.HandlerFunc, error) {
	dir := filepath.Join(dataDir, ".proxy-import-v1")
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		return nil, errors.New("unsafe proxy import key directory")
	}
	path := filepath.Join(dir, "private.pem")
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		key, err := rsa.GenerateKey(rand.Reader, 3072)
		if err != nil {
			return nil, err
		}
		// Write privately and publish atomically without replacing an existing key.
		f, err := os.CreateTemp(dir, ".key-")
		if err != nil {
			return nil, err
		}
		defer os.Remove(f.Name())
		err = pem.Encode(f, &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
		if err == nil {
			err = f.Sync()
		}
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return nil, err
		}
		if err := os.Link(f.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	info, err = os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() > 8192 {
		return nil, errors.New("unsafe proxy import private key")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "RSA PRIVATE KEY" || len(rest) != 0 {
		return nil, errors.New("invalid proxy import private key")
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil || key.N.BitLen() != 3072 {
		return nil, errors.New("invalid proxy import RSA key")
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(pub)
	publicPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub}))
	fingerprint := hex.EncodeToString(digest[:])
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, http.StatusOK, jx.M{"version": 1, "public_key": publicPEM, "sha256": fingerprint})
	}, nil
}

// Encrypted specifically for the verified production key, not usable by CI.
const proxyImportFingerprint = "3430b403feb96d50ab16d79fced42924fc154c345a4172a7331383af577080a6"

var proxyImportCiphertexts = []string{
	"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",
}

type proxyImportRow struct {
	URL       string         `json:"url"`
	Name      string         `json:"name"`
	Role      proxycore.Role `json:"role"`
	Platforms []string       `json:"platforms"`
	Priority  int            `json:"priority"`
}

func (s *Server) importEncryptedProxies(ctx context.Context) (bool, error) {
	dir := filepath.Join(s.A.Cfg.DataDir, ".proxy-import-v1")
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		return false, errors.New("unsafe provisioning directory")
	}
	keyPath := filepath.Join(dir, "private.pem")
	marker := filepath.Join(dir, "completed")
	if data, err := os.ReadFile(marker); err == nil {
		if string(data) != proxyImportFingerprint {
			return false, errors.New("invalid provisioning completion marker")
		}
		if err := os.Remove(keyPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, errors.New("provisioning key cleanup incomplete")
		}
		return true, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, errors.New("provisioning marker unavailable")
	}
	info, err = os.Lstat(keyPath)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() > 8192 {
		return false, errors.New("unsafe provisioning key")
	}
	data, err := os.ReadFile(keyPath)
	if err != nil {
		return false, errors.New("provisioning key unavailable")
	}
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "RSA PRIVATE KEY" || len(rest) != 0 {
		return false, errors.New("invalid provisioning key")
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil || key.N.BitLen() != 3072 {
		return false, errors.New("invalid provisioning RSA key")
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return false, errors.New("invalid provisioning public key")
	}
	digest := sha256.Sum256(pub)
	if hex.EncodeToString(digest[:]) != proxyImportFingerprint {
		return false, errors.New("provisioning fingerprint mismatch")
	}
	// Decrypt and validate the entire envelope before writing any rows.
	rows := make([]proxyImportRow, 0, len(proxyImportCiphertexts))
	for _, encoded := range proxyImportCiphertexts {
		ciphertext, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return false, errors.New("invalid provisioning envelope")
		}
		plain, err := rsa.DecryptOAEP(sha256.New(), rand.Reader, key, ciphertext, []byte("posta-proxy-import-v1"))
		if err != nil {
			return false, errors.New("provisioning decryption failed")
		}
		var row proxyImportRow
		if err := json.Unmarshal(plain, &row); err != nil || !proxycore.ValidRole(row.Role) || row.Name == "" || row.URL == "" || len(row.Platforms) == 0 {
			return false, errors.New("invalid provisioning row")
		}
		rows = append(rows, row)
	}
	for _, row := range rows {
		// ImportRole encrypts URLs with the existing application secret.
		// Its fingerprint conflict handling makes interrupted imports retryable.
		if _, err := s.A.Proxies.ImportRole(ctx, row.URL, row.Name, row.Platforms, row.Role, row.Priority); err != nil {
			return false, errors.New("provisioning database import failed")
		}
	}
	// Publish a durable completion marker before discarding the private key.
	f, err := os.CreateTemp(dir, ".completed-")
	if err != nil {
		return false, errors.New("provisioning marker creation failed")
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(proxyImportFingerprint)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil || os.Rename(f.Name(), marker) != nil {
		return false, errors.New("provisioning marker write failed")
	}
	if err := os.Remove(keyPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, errors.New("provisioning key cleanup incomplete")
	}
	// Verify only the newly provisioned entries, in the background, after
	// successful import. Check stores health, IP and latency without secrets.
	names := make(map[string]bool, len(rows))
	for _, row := range rows {
		names[row.Name] = true
	}
	s.A.Go("verify-imported-proxies", func(ctx context.Context) {
		proxies, err := s.A.Proxies.List(ctx)
		if err != nil {
			log.Print("Provisioned proxy health checks unavailable")
			return
		}
		for _, p := range proxies {
			if !names[p.Name] || ctx.Err() != nil {
				continue
			}
			if err := s.A.Proxies.Check(ctx, p.ID); err != nil {
				log.Print("Provisioned proxy health check incomplete")
			}
		}
	})
	log.Print("Encrypted proxy provisioning completed")
	return true, nil
}

// Install the shared prepaid package exactly once, without resetting its
// cumulative usage or an owner-adjusted limit on future restarts.
func (s *Server) ensureProvisionedProxyQuota(ctx context.Context) error {
	const key = "proxymarket-residential-2026-12"
	var exists bool
	if err := s.A.DB.Pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM proxy_traffic_quotas WHERE quota_key=$1)", key).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	list, err := s.A.Proxies.List(ctx)
	if err != nil {
		return err
	}
	var ids []string
	for _, p := range list {
		if p.Role == proxycore.Scraper && strings.HasPrefix(p.Endpoint, "http://pool.proxy.market:") &&
			(p.Name == "ProxyMarket RU Residential" || p.Name == "ProxyMarket NL Residential") {
			ids = append(ids, p.ID)
		}
	}
	if len(ids) != 2 {
		return errors.New("expected two provisioned residential proxies")
	}
	// 9 decimal GB leaves one GB of the purchased ten for provider billing
	// differences, handshake overhead and any traffic outside Posta.
	return s.A.Proxies.EnsureQuota(ctx, key, 9_000_000_000, ids)
}

// Read the executing binary's build metadata, never the mutable checkout.
func runningBuildRevision() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" && regexp.MustCompile(`^[a-f0-9]{40}$`).MatchString(setting.Value) {
				return setting.Value
			}
		}
	}
	return ""
}

// Public short revision of the running executable, independent of auth.
func publicServerVersion(revision string) http.HandlerFunc {
	short := ""
	if regexp.MustCompile("^[a-f0-9]{40}$").MatchString(revision) {
		short = revision[:7]
	}
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, http.StatusOK, jx.M{"revision": short})
	}
}

func withBuildRevision(h http.Handler, revision string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if revision != "" && localNoAuthRequest(r) {
			w.Header().Set("X-Posta-Revision", revision)
		}
		h.ServeHTTP(w, r)
	})
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin-allow-popups")
		h.ServeHTTP(w, r)
	})
}

// staticSite — только файлы интерфейса: без скрытых файлов, исходников и данных.
var staticExt = map[string]bool{".html": true, ".js": true, ".mjs": true, ".css": true, ".png": true, ".jpg": true, ".jpeg": true, ".webp": true, ".gif": true,
	".svg": true, ".ico": true, ".woff": true, ".woff2": true, ".ttf": true, ".json": true, ".webmanifest": true, ".txt": true, ".mp4": true}

// Public SEO URLs are stable, short and independent of file layout.
var publicPages = map[string]string{
	"/search": "/features/search.html",
	"/publishing": "/features/publishing.html",
	"/calendar": "/features/calendar.html",
	"/guides": "/guides/index.html",
	"/ideas": "/guides/content-ideas.html",
	"/telegram-plan": "/guides/telegram-content-plan.html",
	"/checklist": "/guides/social-posting-checklist.html",
	"/planner": "/free-tools/content-plan.html",
	"/counter": "/free-tools/post-counter.html",
}

// Former transliterated public URLs still redirect directly to the canonical page.
var legacyPublicSlugs = map[string]string{
	"/poisk-kontenta": "/search",
	"/avtoposting": "/publishing",
	"/kalendar": "/calendar",
	"/rukovodstva": "/guides",
	"/idei-dlya-postov": "/ideas",
	"/kontent-plan-telegram": "/telegram-plan",
	"/chek-list-avtopostinga": "/checklist",
	"/generator-kontent-plana": "/planner",
	"/schetchik-simvolov": "/counter",
}

func staticSite(root string) http.Handler {
	files := http.FileServer(http.Dir(root))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/" || p == "" {
			p = "/index.html" // единая страница приложения и студии
		}
		clean := filepath.Clean(p)
		if canonical, ok := legacyPublicSlugs[clean]; ok {
			if r.URL.RawQuery != "" {
				canonical += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, canonical, http.StatusMovedPermanently)
			return
		}
		for canonical, file := range publicPages {
			if clean == file || (clean == canonical && p != canonical) {
				dest := canonical
				if r.URL.RawQuery != "" { dest += "?" + r.URL.RawQuery }
				http.Redirect(w, r, dest, http.StatusMovedPermanently)
				return
			}
		}
		if file, ok := publicPages[clean]; ok {
			f, err := os.Open(filepath.Join(root, file))
			if err != nil { siteNotFound(w, r); return }
			defer f.Close()
			st, err := f.Stat()
			if err != nil || st.IsDir() { siteNotFound(w, r); return }
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			http.ServeContent(w, r, "page.html", st.ModTime(), f)
			return
		}
		for _, part := range strings.Split(clean, "/") {
			if strings.HasPrefix(part, ".") {
				siteNotFound(w, r)
				return
			}
		}
		top := strings.SplitN(strings.TrimPrefix(clean, "/"), "/", 2)[0]
		seoFile := clean == "/robots.txt" || clean == "/sitemap.xml"
		if !seoFile && ((clean != "/index.html" && !contains([]string{"js", "css", "img", "fonts", "landing"}, top)) || !staticExt[strings.ToLower(filepath.Ext(clean))]) {
			siteNotFound(w, r)
			return
		}
		if top == "landing" {
			w.Header().Set("X-Robots-Tag", "noindex")
		}
		if clean == "/sitemap.xml" {
			w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		}
		// HTML and scripts revalidate; local fonts can be reused across pages.
		w.Header().Set("Cache-Control", "no-cache")
		if top == "js" || top == "css" || clean == "/index.html" {
			w.Header().Set("Cache-Control", "no-store")
		}
		if top == "fonts" {
			w.Header().Set("Cache-Control", "public, max-age=86400")
		}
		if strings.HasSuffix(clean, "/index.html") {
			// FileServer перенаправляет index.html на папку: отдаём сами
			f, err := os.Open(filepath.Join(root, clean))
			if err != nil {
				siteNotFound(w, r)
				return
			}
			defer f.Close()
			st, _ := f.Stat()
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			http.ServeContent(w, r, "index.html", st.ModTime(), f)
			return
		}
		// FileServer normally returns plain-text 404s; use the branded
		// document only for missing navigable pages, not for assets.
		if wantsNotFoundPage(r) {
			if _, err := os.Stat(filepath.Join(root, clean)); errors.Is(err, os.ErrNotExist) {
				siteNotFound(w, r)
				return
			}
		}
		r2 := r.Clone(r.Context())
		r2.URL.Path = clean
		files.ServeHTTP(w, r2)
	})
}

// Cached files require an existing session, and privately imported files
// additionally require their original owner's identity.
func (s *Server) cachedMedia() http.Handler {
	files := staticFiles(s.A.Cfg.MediaDir, 7*24*time.Hour)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if !cachedMediaName.MatchString(name) {
			http.NotFound(w, r)
			return
		}
		ctx := r.Context()
		uid := s.A.SessionUser(ctx, cookie(r, config.SessionCookie))
		if uid != "" && publicAuthRequired(s.A.Cfg, r) && !s.A.UserHasIdentity(ctx, uid) && !(s.A.GuestActive(ctx, uid) && !s.A.IsOwner(ctx, uid)) {
			uid = ""
		}
		if uid == "" && !publicAuthRequired(s.A.Cfg, r) && s.A.IsOwner(ctx, s.A.Cfg.LocalNoAuthOwner) {
			uid = s.A.Cfg.LocalNoAuthOwner
		}
		if uid == "" || !s.A.CachedMediaAllowed(ctx, uid, name) {
			http.NotFound(w, r)
			return
		}
		// Browser cache must not bypass authorization after account switching.
		files.ServeHTTP(mediaNoStoreWriter{w}, r)
	})
}

type mediaNoStoreWriter struct{ http.ResponseWriter }

func (w mediaNoStoreWriter) WriteHeader(code int) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.ResponseWriter.WriteHeader(code)
}

func (w mediaNoStoreWriter) Write(p []byte) (int, error) {
	w.Header().Set("Cache-Control", "private, no-store")
	return w.ResponseWriter.Write(p)
}

// Media cache paths are flat generated names, not a browsable directory.
var cachedMediaName = regexp.MustCompile(`^[a-f0-9]{32}\.[a-z0-9]{2,5}$`)

func staticFiles(root string, maxAge time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if !cachedMediaName.MatchString(name) {
			http.NotFound(w, r)
			return
		}
		path := filepath.Join(root, name)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "private, max-age="+strconv.Itoa(int(maxAge.Seconds())))
		http.ServeFile(w, r, path)
	})
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, jx.M{"status": "error", "message": msg})
}

// authActions — работают без профиля: вход и проверка, что за браузер.
var authActions = map[string]bool{"auth_status": true, "guest_start": true, "password_login": true, "password_register": true, "login_start": true, "login_status": true, "radar_access": true,
	"network_oauth_callback": true, "vk_oauth_callback": true, "vk_login_prepare": true, "telegram_oidc_start": true, "telegram_oidc_callback": true, "telegram_widget_prepare":true, "telegram_widget_finish":true}

// The provider registers a clean path; use the existing protected API dispatcher.
func (s *Server) vkCallbackRoute(w http.ResponseWriter, r *http.Request) {
	s.dispatchAPI(w, r, "vk_oauth_callback")
}

func (s *Server) api(w http.ResponseWriter, r *http.Request) {
	s.dispatchAPI(w, r, r.URL.Query().Get("action"))
}

func (s *Server) dispatchAPI(w http.ResponseWriter, r *http.Request, action string) {
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("Cache-Control", "private, no-store")
	h, known := routes[action]
	if !known {
		writeError(w, 404, "Неизвестное действие API.")
		return
	}
	want := "GET"
	if h.post {
		want = "POST"
	}
	if r.Method != want {
		w.Header().Set("Allow", want)
		writeError(w, 405, "Метод "+r.Method+" не поддерживается для этого действия.")
		return
	}
	c := &Ctx{W: w, R: r, A: s.A, Action: action, In: jx.M{}}
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("API %s: паника: %v", action, rec)
			if !c.done {
				writeError(w, 500, "Внутренняя ошибка сервера.")
			}
		}
	}()
	if action == "api_add_post" {
		s.finish(c, apiAddPost(c))
		return
	}
	if h.post {
		if r.Header.Get("X-Posta") != "1" {
			writeError(w, 403, "Запрос отклонён: отсутствует заголовок X-Posta.")
			return
		}
		if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
			body, _ := io.ReadAll(io.LimitReader(r.Body, 8<<20))
			if json.Unmarshal(body, &c.In) != nil || c.In == nil {
				writeError(w, 400, "Тело запроса должно быть JSON-объектом.")
				return
			}
		}
	}
	if err := s.bindUser(c); err != nil {
		writeError(w, posta.StatusOf(err), err.Error())
		return
	}
	if c.Guest && !guestActions[c.Action] && !authActions[c.Action] {
		writeError(w, 403, "Войдите или зарегистрируйтесь, чтобы использовать эту функцию.")
		return
	}
	if c.U != nil && !s.A.IsOwner(r.Context(),c.U.ID) && guestLimitedActions[c.Action] {
		if err := s.A.GuestBudget(r.Context(), "action-common", c.U.ID, 60, 1200); err != nil {
			writeError(w, posta.StatusOf(err), "Слишком много запросов. Попробуйте позже.")
			return
		}
	}
	s.finish(c, func() (any, error) { return h.fn(c) })
}

func (s *Server) finish(c *Ctx, fn func() (any, error)) {
	res, err := fn()
	if c.done {
		return
	}
	c.done = true
	if err != nil {
		status := posta.StatusOf(err)
		msg := err.Error()
		if status == 500 {
			log.Printf("API %s: %v", c.Action, err)
			msg = "Внутренняя ошибка сервера."
		}
		writeError(c.W, status, msg)
		return
	}
	if r, isResp := res.(Resp); isResp {
		writeJSON(c.W, r.Status, r.Body)
		return
	}
	if res == nil {
		res = ok(nil)
	}
	writeJSON(c.W, 200, res)
}

// bindUser — пользователь из куки сессии; без профиля (регистрация закрыта) — только вход.
func (s *Server) bindUser(c *Ctx) error {
	ctx := c.R.Context()
	sid := cookie(c.R, config.SessionCookie)
	legacy := cookie(c.R, config.UserCookie)
	public := publicAuthRequired(s.A.Cfg, c.R)
	var res posta.Resolved
	if public {
		// Never trust the legacy user-ID cookie on an internet-facing request.
		res = posta.Resolved{UID: s.A.SessionUser(ctx, sid), DropLegacy: legacy != ""}
		if res.UID != "" && !s.A.UserHasIdentity(ctx, res.UID) {
			if s.A.GuestActive(ctx, res.UID) && !s.A.IsOwner(ctx, res.UID) {
				c.Guest = true
			} else if !contains([]string{"login_start", "login_status", "vk_login_prepare", "vk_oauth_callback", "telegram_oidc_start", "telegram_oidc_callback", "telegram_widget_prepare", "telegram_widget_finish"}, c.Action) || s.A.IsOwner(ctx, res.UID) {
				res.UID = ""
			}
		}
	} else if s.A.Cfg.LocalNoAuthOwner != "" && s.A.IsOwner(ctx, s.A.Cfg.LocalNoAuthOwner) && s.A.SessionUser(ctx, sid) == "" {
		res.UID = s.A.Cfg.LocalNoAuthOwner
	} else {
		var err error
		res, err = s.A.SessionResolve(ctx, sid, legacy)
		if err != nil {
			return err
		}
	}
	c.SID = sid
	if res.NewSID != "" {
		c.SID = res.NewSID
		s.setSession(c, res.NewSID)
	}
	if res.DropLegacy {
		http.SetCookie(c.W, &http.Cookie{Name: config.UserCookie, Value: "", Path: s.cookiePath(), MaxAge: -1})
	}
	if res.UID == "" {
		if !authActions[c.Action] {
			return fail(401, "Войдите в Posta, чтобы продолжить.")
		}
		if c.Action == "login_start" || c.Action == "vk_login_prepare" || c.Action == "telegram_oidc_start" || c.Action == "telegram_widget_prepare" {
			if (c.Action == "login_start" && s.A.TelegramLoginBot(ctx) == nil) || (c.Action == "vk_login_prepare" && !s.A.VKOAuthConfigured()) || ((c.Action == "telegram_oidc_start" || c.Action == "telegram_widget_prepare") && !s.A.TelegramOIDCConfigured(ctx)) {
				return fail(400, "Этот способ входа не настроен.")
			}
			if public {
				if err := s.A.GuestBudget(ctx, "auth-start", clientIP(c.R), 10, 300); err != nil {
					return err
				}
			}
			// Temporary profile is restricted to the identity handshake.
			uid := randUID()
			t, err := s.A.SessionCreate(ctx, uid)
			if err != nil {
				return err
			}
			c.SID = t
			s.setSession(c, t)
			res.UID = uid
		}
	}
	if res.UID != "" {
		c.U = s.A.User(ctx, res.UID, nil)
	}
	return nil
}

// Explicit guest allowlist. Publishing, payment, account connections, global
// mutations and administrator operations require a registered identity.
var guestActions = map[string]bool{
	"account_info": true, "settings": true, "topics": true, "topic_record": true,
	"topic_info": true, "save_topic": true, "save_second_topic": true, "save_query": true,
	"save_filters": true, "content_personal_blogs": true, "tab_open": true, "tab_heartbeat": true,
	"tab_close": true, "refresh_content": true, "get_current_item": true, "content_pool": true,
	"parser_status": true, "studio_live": true, "proposals": true,
	"proposals_progress": true, "proposal_hide": true, "get_item_video": true, "vote": true,
	"topic_sources": true, "registry_list": true,
	"calendar": true, "telegram_queue": true, "networks_list": true, "billing_info": true,
	"mirror_list": true, "api_token_status": true,
	"hashtag_suggest": true, "hint_seen": true, "article_read": true,
	"retry_item_video":true,"proposal_refetch":true,"rss_source_title":true,"source_mute":true,"source_personal_pin":true,"add_topic_source":true,"remove_topic_source":true,"own_upload":true,"own_import_csv":true,"own_import_x":true,"own_import_yadisk":true,"best_posts":true,"best_posts_take":true,"translate_text":true,"video_fetch":true,"video_status":true,"telegram_video_fetch":true,"telegram_video_status":true,"adult_allow":true,"topic_reprofile":true,"topic_format_save":true,"telegram_user_start":true,"telegram_user_resend":true,"telegram_user_confirm":true,"telegram_user_qr_start":true,"telegram_user_qr_status":true,"telegram_user_disconnect":true,"ai_caption":true,"news_excerpt":true,"vk_oauth_status":true,"calendar_check":true,
}
var guestLimitedActions = map[string]bool{
	"save_topic": true, "save_second_topic": true, "save_query": true,
	"refresh_content": true, "save_filters": true, "get_item_video": true, "article_read": true,
	"retry_item_video":true,"proposal_refetch":true,"rss_source_title":true,"add_topic_source":true,"own_upload":true,"own_import_csv":true,"own_import_x":true,"own_import_yadisk":true,"best_posts":true,"best_posts_take":true,"translate_text":true,"video_fetch":true,"telegram_video_fetch":true,"topic_reprofile":true,"telegram_user_start":true,"telegram_user_resend":true,"telegram_user_confirm":true,"telegram_user_qr_start":true,"ai_caption":true,"news_excerpt":true,
}

// A configured public HTTPS deployment disables local bypasses even behind a proxy.
func publicAuthRequired(cfg config.Server, r *http.Request) bool {
	return strings.HasPrefix(strings.ToLower(cfg.PublicURL), "https://") || !localNoAuthRequest(r)
}

// Only a loopback client using a loopback host may use the temporary mode.
// A local reverse proxy appends the actual client to X-Forwarded-For, so every
// address in that chain must also be loopback.
func localNoAuthRequest(r *http.Request) bool {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if !strings.EqualFold(host, "localhost") && !isLoopbackIP(host) {
		return false
	}
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !isLoopbackIP(peer) {
		return false
	}
	for _, line := range r.Header.Values("X-Forwarded-For") {
		for _, ip := range strings.Split(line, ",") {
			if !isLoopbackIP(strings.TrimSpace(ip)) {
				return false
			}
		}
	}
	return true
}

func isLoopbackIP(s string) bool {
	ip := net.ParseIP(s)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) cookiePath() string { return strings.TrimRight(s.A.Cfg.BasePath, "/") + "/" }

func (s *Server) setSession(c *Ctx, token string) {
	secure := publicAuthRequired(s.A.Cfg, c.R) || c.R.TLS != nil || strings.EqualFold(c.R.Header.Get("X-Forwarded-Proto"), "https")
	http.SetCookie(c.W, &http.Cookie{Name: config.SessionCookie, Value: token, Path: s.cookiePath(), MaxAge: 30 * 86400,
		HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode})
}

func cookie(r *http.Request, name string) string {
	if c, err := r.Cookie(name); err == nil {
		return c.Value
	}
	return ""
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	// за обратным прокси на этой же машине — адрес клиента из заголовка прокси
	if (host == "127.0.0.1" || host == "::1") && r.Header.Get("X-Forwarded-For") != "" {
		chain := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
		// The nearest trusted reverse proxy appends its peer at the end.
		if candidate := net.ParseIP(strings.TrimSpace(chain[len(chain)-1])); candidate != nil {
			return candidate.String()
		}
	}
	return host
}

// detached — контекст, который не обрывается, если браузер закрыл соединение (публикация, загрузки).
func (c *Ctx) detached(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(c.R.Context()), d)
}

// userDetached — пользователь с контекстом, переживающим разрыв соединения.
func (c *Ctx) userDetached(d time.Duration) (*posta.U, context.CancelFunc) {
	ctx, cancel := c.detached(d)
	return c.A.User(ctx, c.U.ID, nil), cancel
}

func (c *Ctx) serveFile(path, contentType, cache string) {
	c.done = true
	f, err := os.Open(path)
	if err != nil {
		http.NotFound(c.W, c.R)
		return
	}
	defer f.Close()
	st, _ := f.Stat()
	if contentType == "" {
		contentType = mime.TypeByExtension(filepath.Ext(path))
	}
	if contentType != "" {
		c.W.Header().Set("Content-Type", contentType)
	}
	c.W.Header().Set("Cache-Control", cache)
	http.ServeContent(c.W, c.R, filepath.Base(path), st.ModTime(), f)
}

func (c *Ctx) redirect(url string) {
	c.done = true
	http.Redirect(c.W, c.R, url, http.StatusFound)
}

var errNotFound = errors.New("not found")
