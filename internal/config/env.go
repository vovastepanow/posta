package config

import (
	"bufio"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Server — параметры сервера: из переменных окружения, а если их нет — из файла posta.env рядом с бинарником
// или в рабочей папке (KEY=VALUE, # — комментарий). Секреты (ключи API) — только здесь, не в коде и не в git.
type Server struct {
	Root             string // папка проекта: web/, data/
	Listen           string // адрес HTTP, по умолчанию 127.0.0.1:8090
	BasePath         string // префикс за обратным прокси, например /posta
	PostgresDSN      string
	ClickHouse       string // адрес ClickHouse (tcp), пусто — без аналитики
	CHDatabase       string
	MediaDir         string // кэш медиа (было MEDIA_CACHE_DIR)
	MediaURL         string // как медиа видно браузеру (относительно BasePath)
	MediaMaxBytes    int64  // shared media cache, including personal media
	DiskReserveBytes int64  // leave this much free on the media filesystem
	DataDir          string // data/: выгрузки, очередь файлов, кэши yt-dlp
	SecretKeyFile    string
	PublicURL        string // https-адрес сайта: возвраты из OAuth соцсетей и VK

	OllamaURL          string
	PublisherGroqKey   string // optional, dedicated free-plan key for public prepared-topic retrieval
	OpenRouterKey      string
	ProxyDirect        bool // development/local: never use configured external proxies
	RUProxyURL         string
	RUScraperProxy     string
	GlobalScraperProxy string
	RUMediaProxy       string
	GlobalMediaProxy   string
	OpenRouterURL      string
	OpenRouterTitle    string // заголовок X-Title для статистики OpenRouter

	VKClientID      string
	VKRedirectURI   string
	VKServiceToken  string
	VKOAuthScope    string
	TelegramAPIID   string
	TelegramAPIHash string
	NetworkKeys     map[string]string // REDDIT_CLIENT_ID, X_CLIENT_SECRET… — ключи приложений соцсетей

	FFmpeg  string
	FFprobe string
	YtDlp   string
	Chrome  string

	LocalEmbedSocket   string // optional local-only encoder Unix socket
	LocalEmbedRevision string // immutable EmbeddingGemma 2 snapshot revision

	Dev              bool   // режим разработки: подробные ошибки, без запуска сборщиков из вкладок (POSTA_DEV=1)
	LocalNoAuthOwner string // временный вход без пароля только с этого компьютера
}

func LoadServer() Server {
	root := env("POSTA_ROOT", "")
	if root == "" {
		root, _ = os.Getwd()
	}
	loadEnvFile(filepath.Join(root, "posta.env"))
	s := Server{
		Root:               root,
		Listen:             env("POSTA_LISTEN", "127.0.0.1:8090"),
		BasePath:           strings.TrimRight(env("POSTA_BASE_PATH", ""), "/"),
		PostgresDSN:        env("POSTA_PG", "postgres://posta@127.0.0.1:5432/posta?sslmode=disable"),
		ClickHouse:         env("POSTA_CH", ""),
		CHDatabase:         env("POSTA_CH_DB", "posta"),
		MediaDir:           env("POSTA_MEDIA_DIR", filepath.Join(root, "media_cache")),
		MediaURL:           env("POSTA_MEDIA_URL", "media_cache"),
		MediaMaxBytes:      positiveBytes("POSTA_MEDIA_MAX_BYTES", 16<<30),
		DiskReserveBytes:   positiveBytes("POSTA_DISK_RESERVE_BYTES", 5<<30),
		DataDir:            env("POSTA_DATA_DIR", filepath.Join(root, "data")),
		SecretKeyFile:      env("POSTA_SECRET_KEY_FILE", filepath.Join(root, "secret.key")),
		PublicURL:          strings.TrimRight(env("POSTA_PUBLIC_URL", ""), "/"),
		OllamaURL:          strings.TrimRight(env("OLLAMA_URL", "http://localhost:11434"), "/"),
		OpenRouterKey:      env("OPENROUTER_API_KEY", ""),
		RUProxyURL:         env("POSTA_RU_PROXY_URL", ""),
		RUScraperProxy:     env("POSTA_RU_SCRAPER_PROXY", ""),
		GlobalScraperProxy: env("POSTA_GLOBAL_SCRAPER_PROXY", ""),
		RUMediaProxy:       env("POSTA_RU_MEDIA_PROXY", ""),
		GlobalMediaProxy:   env("POSTA_GLOBAL_MEDIA_PROXY", ""),
		OpenRouterURL:      strings.TrimRight(env("OPENROUTER_URL", "https://openrouter.ai/api/v1"), "/"),
		OpenRouterTitle:    env("OPENROUTER_TITLE", "Posta"),
		VKClientID:         vkClientID(root),
		VKRedirectURI:      env("VK_REDIRECT_URI", ""),
		VKServiceToken:     env("VK_SERVICE_TOKEN", ""),
		VKOAuthScope:       env("VK_OAUTH_SCOPE", ""),
		TelegramAPIID:      env("POSTA_TELEGRAM_API_ID", ""),
		TelegramAPIHash:    env("POSTA_TELEGRAM_API_HASH", ""),
		FFmpeg:             env("FFMPEG", "ffmpeg"),
		FFprobe:            env("FFPROBE", "ffprobe"),
		YtDlp:              env("YTDLP", filepath.Join(root, "tools/bin/yt-dlp")),
		Chrome:             env("CHROME", "google-chrome"),
		LocalEmbedSocket:   env("POSTA_LOCAL_EMBED_SOCKET", ""),
		LocalEmbedRevision: env("POSTA_LOCAL_EMBED_REVISION", ""),
		Dev:                env("POSTA_DEV", "") == "1",
		LocalNoAuthOwner:   env("POSTA_LOCAL_NO_AUTH_OWNER", ""),
		NetworkKeys:        map[string]string{},
	}
	path := env("POSTA_PUBLISHER_GROQ_FREE_KEY_FILE", filepath.Join(s.DataDir, "provider-secrets", "publisher-groq-free.key"))
	if key, err := os.ReadFile(path); err == nil {
		s.PublisherGroqKey = strings.TrimSpace(string(key))
	}
	s.ProxyDirect = deploymentUsesDirectNetwork(root, s.PublicURL, s.Dev, os.Getenv("POSTA_PROXY_MODE"))
	if s.LocalNoAuthOwner == "" {
		if b, err := os.ReadFile(filepath.Join(root, ".local-no-auth-owner")); err == nil {
			s.LocalNoAuthOwner = strings.TrimSpace(string(b))
		}
	}
	for _, name := range []string{"REDDIT", "TUMBLR", "LINKEDIN", "PINTEREST", "YOUTUBE", "X", "THREADS", "INSTAGRAM"} {
		for _, part := range []string{"_CLIENT_ID", "_CLIENT_SECRET"} {
			if v := env(name+part, ""); v != "" {
				s.NetworkKeys[name+part] = v
			}
		}
	}
	if v := env("OK_APP_KEY", ""); v != "" {
		s.NetworkKeys["OK_APP_KEY"] = v
	}
	if v := env("DISCORD_BOT_TOKEN", ""); v != "" {
		s.NetworkKeys["DISCORD_BOT_TOKEN"] = v
	}
	if v := env("THREADS_ACCESS_TOKEN", ""); v != "" {
		s.NetworkKeys["THREADS_ACCESS_TOKEN"] = v
	}
	for _, name := range []string{"INSTAGRAM_ACCESS_TOKEN", "INSTAGRAM_BUSINESS_ACCOUNT_ID", "FACEBOOK_PAGE_ACCESS_TOKEN", "FACEBOOK_PAGE_ID", "META_GRAPH_API_VERSION", "BRAVE_SEARCH_API_KEY"} {
		if v := env(name, ""); v != "" {
			s.NetworkKeys[name] = v
		}
	}
	return s
}

// The application ID is public. The local file allows a deployment to set it
// without exposing any of the secrets in posta.env to the web-service user.
func vkClientID(root string) string {
	if id := strings.TrimSpace(os.Getenv("VK_CLIENT_ID")); id != "" {
		return id
	}
	b, err := os.ReadFile(filepath.Join(root, "vk-client-id"))
	if err != nil {
		return ""
	}
	id := strings.TrimSpace(string(b))
	if len(id) == 0 || len(id) > 20 {
		return ""
	}
	for _, c := range id {
		if c < '0' || c > '9' {
			return ""
		}
	}
	return id
}

// URL сайта для ссылок наружу (возврат из OAuth): POSTA_PUBLIC_URL или пусто.
func (s Server) Abs(path string) string { return s.PublicURL + "/" + strings.TrimLeft(path, "/") }

func env(name, def string) string {
	if v, ok := os.LookupEnv(name); ok && v != "" {
		return v
	}
	return def
}

func positiveBytes(name string, fallback int64) int64 {
	n, err := strconv.ParseInt(os.Getenv(name), 10, 64)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

// EnvInt — целое из окружения (для тонкой настройки без пересборки).
func EnvInt(name string, def int) int {
	if v, err := strconv.Atoi(env(name, "")); err == nil {
		return v
	}
	return def
}

// loadEnvFile дописывает в окружение переменные из файла; уже заданные в окружении не перекрываются.
func loadEnvFile(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.Trim(strings.TrimSpace(val), `"'`)
		if _, set := os.LookupEnv(key); !set {
			os.Setenv(key, val)
		}
	}
}

// DeploymentBranch is stamped by the updater. The checkout marker also covers
// the first deployment of a new updater by an older running script.
var DeploymentBranch string

func deploymentUsesDirectNetwork(root, publicURL string, dev bool, mode string) bool {
	if dev || DeploymentBranch == "development" {
		return true
	}
	if raw, err := os.ReadFile(filepath.Join(root, ".git", "HEAD")); err == nil &&
		strings.TrimSpace(string(raw)) == "ref: refs/heads/development" {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(mode), "direct") {
		return true
	}
	u, err := url.Parse(publicURL)
	if err != nil || u.Hostname() == "" {
		return true
	}
	host := strings.ToLower(u.Hostname())
	return host == "localhost" || host == "127.0.0.1" || host == "::1" ||
		strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local")
}
