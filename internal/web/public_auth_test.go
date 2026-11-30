package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"posta/internal/config"
	"posta/internal/db"
	"posta/internal/posta"
)

func TestPublicAuthDisablesLocalBypass(t *testing.T) {
	r := httptest.NewRequest("GET", "http://localhost/", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	if publicAuthRequired(config.Server{}, r) {
		t.Fatal("local development unexpectedly blocked")
	}
	if !publicAuthRequired(config.Server{PublicURL: "https://posta.rocks"}, r) {
		t.Fatal("public deployment allowed local bypass")
	}
	r.Host = "posta.rocks"
	if !publicAuthRequired(config.Server{}, r) {
		t.Fatal("public host allowed anonymous access")
	}
}

func TestPublicRegistrationPostgres(t *testing.T) {
	dsn := os.Getenv("POSTA_TEST_PG")
	if dsn == "" {
		t.Skip("POSTA_TEST_PG not set")
	}
	ctx := context.Background()
	d, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.Migrate(ctx); err != nil {
		d.Close()
		t.Fatal(err)
	}
	d.Close()
	dir := t.TempDir()
	a, err := posta.New(ctx, config.Server{PostgresDSN: dsn, DataDir: dir, MediaDir: filepath.Join(dir, "media"), SecretKeyFile: filepath.Join(dir, "secret.key"), PublicURL: "https://posta.rocks", Dev: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	login := "auth-test-" + randUID()[:12]
	defer a.DB.Pool.Exec(ctx, "DELETE FROM users WHERE login=$1", login)
	defer a.DB.Pool.Exec(ctx, "DELETE FROM login_failures WHERE key IN ($1,$2,$3)", "register:ip:192.0.2.77", "ip:192.0.2.77", "login:"+login)
	h := New(a)
	call := func(method, action, body, sid string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "https://posta.rocks/index.php?action="+action, strings.NewReader(body))
		r.RemoteAddr = "192.0.2.77:1234"
		if method == "POST" {
			r.Header.Set("X-Posta", "1")
			// Match core.js: null body is a POST without JSON content type.
			if body != "" {
				r.Header.Set("Content-Type", "application/json")
			}
		}
		if sid != "" {
			r.AddCookie(&http.Cookie{Name: config.SessionCookie, Value: sid})
		}
		w := httptest.NewRecorder()
		h.api(w, r)
		return w
	}
	if w := call("GET", "account_info", "", ""); w.Code != 401 {
		t.Fatalf("anonymous access: %d", w.Code)
	}
	body := `{"login":"` + login + `","password":"test-long-password","owner":true}`
	w := call("POST", "password_register", body, "")
	if w.Code != 200 {
		t.Fatalf("registration: %d %s", w.Code, w.Body.String())
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Fatalf("unsafe session cookie: %v", cookies)
	}
	sid := cookies[0].Value
	if w := call("GET", "auth_status", "", sid); w.Code != 200 || !strings.Contains(w.Body.String(), `"logged_in":true`) {
		t.Fatalf("session not authenticated: %d %s", w.Code, w.Body.String())
	}
	if w := call("GET", "admin_tunables", "", sid); w.Code != 404 {
		t.Fatalf("new user got admin access: %d", w.Code)
	}
	if w := call("GET", "admin_users", "", sid); w.Code != 404 {
		t.Fatalf("new user can list accounts: %d", w.Code)
	}
	if w := call("POST", "password_register", body, ""); w.Code != 409 {
		t.Fatalf("duplicate login: %d", w.Code)
	}
	if w := call("POST", "logout", "", sid); w.Code != 200 {
		t.Fatalf("logout: %d %s", w.Code, w.Body.String())
	}
	if w := call("GET", "account_info", "", sid); w.Code != 401 {
		t.Fatalf("revoked session still accepted: %d", w.Code)
	}
	if w := call("GET", "auth_status", "", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"registration":true`) {
		t.Fatalf("public registration unexpectedly disabled: %d %s", w.Code, w.Body.String())
	}
	if w := call("POST", "password_login", body, ""); w.Code != 200 {
		t.Fatalf("password login: %d %s", w.Code, w.Body.String())
	}
	guest := call("POST", "guest_start", "", "")
	if guest.Code != 200 || len(guest.Result().Cookies()) != 1 {
		t.Fatalf("guest start: %d %s", guest.Code, guest.Body.String())
	}
	guestSID := guest.Result().Cookies()[0].Value
	guestID := a.SessionUser(ctx, guestSID)
	defer a.DB.Pool.Exec(ctx, "DELETE FROM users WHERE id=$1", guestID)
	defer a.DB.Pool.Exec(ctx, "DELETE FROM login_failures WHERE key IN ($1,$2)", "guest:start:global", "guest:start:192.0.2.77")
	if guestID == "" || !a.GuestActive(ctx, guestID) || a.IsOwner(ctx, guestID) {
		t.Fatal("invalid guest role")
	}
	if w := call("GET", "auth_status", "", guestSID); w.Code != 200 || !strings.Contains(w.Body.String(), `"guest":true`) {
		t.Fatalf("guest status: %d %s", w.Code, w.Body.String())
	}
	if w := call("GET", "account_info", "", guestSID); w.Code != 200 {
		t.Fatalf("guest cannot view app: %d %s", w.Code, w.Body.String())
	}
	for _, action := range []string{"admin_tunables_save", "model_control", "telegram_publish", "credentials_save", "api_token_create"} {
		if w := call("POST", action, "{}", guestSID); w.Code != 403 {
			t.Fatalf("guest action %s: %d", action, w.Code)
		}
	}
	guestLogin := login + "-g"
	guestBody := `{"login":"` + guestLogin + `","password":"guest-test-long-password"}`
	upgrade := call("POST", "password_register", guestBody, guestSID)
	if upgrade.Code != 200 || len(upgrade.Result().Cookies()) != 1 {
		t.Fatalf("guest upgrade: %d %s", upgrade.Code, upgrade.Body.String())
	}
	if a.SessionUser(ctx, guestSID) != "" || a.SessionUser(ctx, upgrade.Result().Cookies()[0].Value) != guestID || a.GuestActive(ctx, guestID) || a.IsOwner(ctx, guestID) {
		t.Fatal("guest upgrade did not preserve the profile and rotate the session")
	}
}

func TestPublicSEOFiles(t *testing.T) {
	h := staticSite(filepath.Join("..", ".."))
	for path, marker := range map[string]string{
		"/": "https://posta.rocks/",
		"/robots.txt": "Sitemap: https://posta.rocks/sitemap.xml",
		"/sitemap.xml": "https://posta.rocks/features/calendar.html",
		"/features/search.html": "<h1>",
		"/features/publishing.html": "<h1>",
		"/features/calendar.html": "<h1>",
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "https://posta.rocks"+path, nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), marker) {
			t.Fatalf("%s: status=%d, missing %q", path, w.Code, marker)
		}
		if w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("public static page allocated a session: %s", path)
		}
	}
	for _, path := range []string{"/missing.html", "/features/missing.html", "/docs/public-auth.md", "/internal/db/migrations/0046_public_guest.sql"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "https://posta.rocks"+path, nil))
		if w.Code != 404 {
			t.Fatalf("unexpected public path %s: %d", path, w.Code)
		}
	}
}
