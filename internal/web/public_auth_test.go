package web

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	shortBody := `{"login":"` + login + `","password":"a7X"}`
	if w := call("POST", "password_register", shortBody, ""); w.Code != 400 {
		t.Fatalf("three-character password accepted: %d %s", w.Code, w.Body.String())
	}
	body := `{"login":"` + login + `","password":"a7X!","owner":true}`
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
	loggedIn := call("POST", "password_login", body, "")
	if loggedIn.Code != 200 || len(loggedIn.Result().Cookies()) != 1 {
		t.Fatalf("password login: %d %s", loggedIn.Code, loggedIn.Body.String())
	}
	userSID := loggedIn.Result().Cookies()[0].Value
	if w := call("GET", "auth_status", "", userSID); w.Code != 200 || !strings.Contains(w.Body.String(), `"owner":false`) {
		t.Fatalf("ordinary account role: %d %s", w.Code, w.Body.String())
	}
	for _, action := range []string{"studio_rejected", "source_autopilot_status", "source_autopilot_sources", "source_autopilot_history", "model_status", "admin_login_bot", "admin_proxies"} {
		if w := call("GET", action, "", userSID); w.Code != 404 {
			t.Fatalf("private diagnostics %s: %d", action, w.Code)
		}
	}
	for _, action := range []string{"admin_proxy_import", "admin_proxy_update", "admin_proxy_delete", "admin_proxy_check"} {
		if w := call("POST", action, "{}", userSID); w.Code != 404 {
			t.Fatalf("ordinary user can manage proxies: %s %d", action, w.Code)
		}
	}
	if w := call("POST", "admin_login_bot_save", `{"token":"not-a-real-token"}`, userSID); w.Code != 404 {
		t.Fatalf("ordinary user can configure login bot: %d", w.Code)
	}

	if w := call("POST", "analyze_image", "{}", userSID); w.Code != 404 {
		t.Fatalf("ordinary user can run admin image test: %d", w.Code)
	}
	if w := call("GET", "account_info&summary=1", "", userSID); w.Code != 200 || !strings.Contains(w.Body.String(), `"account_number":"`) {
		t.Fatalf("short account number missing: %d %s", w.Code, w.Body.String())
	}

	for _, action := range []string{"parser_status", "studio_live"} {
		w := call("GET", action, "", userSID)
		if w.Code != 200 {
			t.Fatalf("user progress %s: %d", action, w.Code)
		}
		for _, key := range []string{"activity", "progress", "last_pass", "source_discovery", "stage"} {
			if strings.Contains(w.Body.String(), `"`+key+`"`) {
				t.Fatalf("user leaked %s: %s", key, w.Body.String())
			}
		}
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
	for _, action := range []string{"admin_tunables_save", "model_control", "telegram_publish", "credentials_save", "api_token_create", "analyze_image", "admin_proxy_import", "admin_proxy_check"} {
		if w := call("POST", action, "{}", guestSID); w.Code != 403 {
			t.Fatalf("guest action %s: %d", action, w.Code)
		}
	}
	for _, action := range []string{"parser_status", "studio_live"} {
		w := call("GET", action, "", guestSID)
		if w.Code != 200 { t.Fatalf("guest progress %s: %d", action, w.Code) }
		for _, key := range []string{"activity", "progress", "last_pass", "source_discovery", "stage"} {
			if strings.Contains(w.Body.String(), `"`+key+`"`) { t.Fatalf("guest leaked %s: %s", key, w.Body.String()) }
		}
	}
	// Both official providers use the same verified-identity completion path.
	for _,provider:=range []string{"telegram","vk"}{
		sid,err:=a.SessionCreate(ctx,randUID())
		if err!=nil{t.Fatal(err)}
		uid:=a.SessionUser(ctx,sid)
		defer a.DB.Pool.Exec(ctx,"DELETE FROM users WHERE id=$1",uid)
		id:=fmt.Sprint(time.Now().UnixNano())
		newSID,err:=a.CompleteSocialLogin(ctx,uid,sid,provider,id,"Test","test")
		if err!=nil||a.SessionUser(ctx,newSID)!=uid||a.SessionUser(ctx,sid)!=""||!a.UserHasIdentity(ctx,uid)||a.IsOwner(ctx,uid){t.Fatalf("%s first login: %v",provider,err)}
		if _,err:=a.CompleteSocialLogin(ctx,uid,sid,provider,id,"","");err==nil{t.Fatal("old session reused")}
		otherSID,err:=a.SessionCreate(ctx,randUID())
		if err!=nil{t.Fatal(err)}
		other:=a.SessionUser(ctx,otherSID)
		defer a.DB.Pool.Exec(ctx,"DELETE FROM users WHERE id=$1",other)
		repeat,err:=a.CompleteSocialLogin(ctx,other,otherSID,provider,id,"","")
		if err!=nil||a.SessionUser(ctx,repeat)!=uid||a.SessionUser(ctx,otherSID)!=""{t.Fatalf("%s repeat login: %v",provider,err)}
	}
	for _,action:=range []string{"telegram_publish","calendar_fill_apply","mirror_save","network_connect","api_token_create"}{
		if w:=call("POST",action,"{}",guestSID);w.Code!=403{t.Fatalf("guest publishing %s: %d",action,w.Code)}
	}
	// Widget nonces are one-time and bound to the exact browser session.
	t.Setenv("POSTA_TELEGRAM_LOGIN_CLIENT_ID","123456789")
	prepared:=call("POST","telegram_widget_prepare","",guestSID)
	if prepared.Code!=200 {t.Fatalf("prepare Telegram widget: %d %s",prepared.Code,prepared.Body.String())}
	var widget struct{ClientID string `json:"client_id"`;Nonce string `json:"nonce"`}
	if err:=json.Unmarshal(prepared.Body.Bytes(),&widget);err!=nil||widget.ClientID!="123456789"||len(widget.Nonce)!=64{t.Fatalf("widget config: %v %s",err,prepared.Body.String())}
	badBody:=fmt.Sprintf(`{"nonce":%q,"id_token":"invalid"}`,widget.Nonce)
	if w:=call("POST","telegram_widget_finish",badBody,userSID);w.Code!=401{t.Fatalf("other session accepted widget: %d",w.Code)}
	var count int
	if err:=a.DB.Pool.QueryRow(ctx,"SELECT COUNT(*) FROM kv WHERE key=$1","tg_widget:"+widget.Nonce).Scan(&count);err!=nil||count!=1{t.Fatalf("other session consumed nonce: %v %d",err,count)}
	// A malformed token is rejected before any external key request.
	if w:=call("POST","telegram_widget_finish",badBody,guestSID);w.Code!=400{t.Fatalf("malformed Telegram token: %d",w.Code)}
	if w:=call("POST","telegram_widget_finish",badBody,guestSID);w.Code!=401{t.Fatalf("replayed Telegram nonce: %d",w.Code)}
	defer a.DB.Pool.Exec(ctx,"DELETE FROM kv WHERE key=$1","tg_widget:"+widget.Nonce)
	guestLogin := login + "-g"
	guestBody := `{"login":"` + guestLogin + `","password":"guest-test-long-password"}`
	upgrade := call("POST", "password_register", guestBody, guestSID)
	if upgrade.Code != 200 || len(upgrade.Result().Cookies()) != 1 {
		t.Fatalf("guest upgrade: %d %s", upgrade.Code, upgrade.Body.String())
	}
	if a.SessionUser(ctx, guestSID) != "" || a.SessionUser(ctx, upgrade.Result().Cookies()[0].Value) != guestID || a.GuestActive(ctx, guestID) || a.IsOwner(ctx, guestID) {
		t.Fatal("guest upgrade did not preserve the profile and rotate the session")
	}
	// Synthetic, already verified Telegram callback rows: no live bot or external
	// Telegram account is required for testing the identity/session boundary.
	tgID := time.Now().UnixNano()
	first := call("POST", "guest_start", "", "")
	if first.Code != 200 || len(first.Result().Cookies()) != 1 {
		t.Fatalf("telegram guest: %d %s", first.Code, first.Body.String())
	}
	firstSID := first.Result().Cookies()[0].Value
	firstID := a.SessionUser(ctx, firstSID)
	defer a.DB.Pool.Exec(ctx, "DELETE FROM users WHERE id=$1", firstID)
	confirm := func(uid string) string {
		token := randUID()
		if _, err := a.DB.Pool.Exec(ctx, `INSERT INTO login_requests(token_hash,user_id,created_at,status,telegram_id,tg_username,tg_name) VALUES($1,$2,$3,'confirmed',$4,'test_user','Test User')`, fmt.Sprintf("%x", sha256.Sum256([]byte(token))), uid, time.Now().Unix(), tgID); err != nil {
			t.Fatal(err)
		}
		return token
	}
	token := confirm(firstID)
	verified := call("GET", "login_status&token="+token, "", firstSID)
	if verified.Code != 200 || !strings.Contains(verified.Body.String(), `"status":"done"`) || len(verified.Result().Cookies()) != 1 {
		t.Fatalf("telegram signup: %d %s", verified.Code, verified.Body.String())
	}
	verifiedSID := verified.Result().Cookies()[0].Value
	if a.SessionUser(ctx, firstSID) != "" || a.SessionUser(ctx, verifiedSID) != firstID || a.GuestActive(ctx, firstID) || !a.UserHasIdentity(ctx, firstID) || a.IsOwner(ctx, firstID) {
		t.Fatal("telegram signup failed to rotate session and preserve guest identity")
	}
	if replay := call("GET", "login_status&token="+token, "", verifiedSID); !strings.Contains(replay.Body.String(), `"status":"expired"`) {
		t.Fatalf("telegram token replay: %s", replay.Body.String())
	}
	secondSID, err := a.SessionCreate(ctx, randUID())
	if err != nil {
		t.Fatal(err)
	}
	secondID := a.SessionUser(ctx, secondSID)
	defer a.DB.Pool.Exec(ctx, "DELETE FROM users WHERE id=$1", secondID)
	repeat := call("GET", "login_status&token="+confirm(secondID), "", secondSID)
	if repeat.Code != 200 || !strings.Contains(repeat.Body.String(), `"status":"done"`) || len(repeat.Result().Cookies()) != 1 || a.SessionUser(ctx, repeat.Result().Cookies()[0].Value) != firstID {
		t.Fatalf("telegram repeat login: %d %s", repeat.Code, repeat.Body.String())
	}
}

func TestPublicSEOFiles(t *testing.T) {
	h := staticSite(filepath.Join("..", ".."))
	for path, marker := range map[string]string{
		"/": "https://posta.rocks/",
		"/robots.txt": "Sitemap: https://posta.rocks/sitemap.xml",
		"/sitemap.xml": "https://posta.rocks/calendar",
		"/search": "<h1>",
		"/publishing": "<h1>",
		"/calendar": "<h1>",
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
