package web

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"time"

	"posta/internal/jx"
	"posta/internal/posta"
)

// ---- VK ID (OAuth 2 + PKCE), одно подключение на сайт ----

func vkRedirect(c *Ctx, result string) (any, error) {
	if !contains([]string{"connected", "signed_in", "misconfigured", "error"}, result) {
		result = "error"
	}
	base := strings.TrimRight(c.A.Cfg.PublicURL, "/")
	if base == "" {
		base = strings.TrimRight(c.A.Cfg.BasePath, "/")
	}
	c.redirect(base + "/?vk=" + url.QueryEscape(result) + "#account")
	return nil, nil
}

func b64url(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func vkOAuthStart(c *Ctx) (any, error) {
	if !c.A.VKOAuthConfigured() {
		return vkRedirect(c, "misconfigured")
	}
	state, verifier := randUID()+randUID()[:16], posta.PKCEVerifier()
	hash := sha256.Sum256([]byte(c.SID))
	if err:=c.A.KVSet(c.R.Context(), "vk_oauth:"+state, jx.M{"verifier": verifier, "uid": c.U.ID, "session":b64url(hash[:]), "at": now()}, 10*time.Minute);err!=nil{return nil,err}
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{"response_type": {"code"}, "client_id": {c.A.VKOAuthClientID()}, "redirect_uri": {c.A.VKOAuthRedirectURI()}, "state": {state},
		"code_challenge": {b64url(sum[:])}, "code_challenge_method": {"S256"}, "lang_id": {"0"}}
	if c.A.Cfg.VKOAuthScope != "" {
		q.Set("scope", c.A.Cfg.VKOAuthScope)
	}
	c.redirect("https://id.vk.ru/authorize?" + q.Encode())
	return nil, nil
}

// VK ID OneTap uses a server-generated challenge bound to this browser session.
func vkLoginPrepare(c *Ctx) (any, error) {
	if !c.A.VKOAuthConfigured() || c.U == nil {
		return nil, fail(400, "VK ID не настроен.")
	}
	state, verifier := randUID()+randUID()[:16], posta.PKCEVerifier()
	sessionHash := sha256.Sum256([]byte(c.SID))
	if err := c.A.KVSet(c.R.Context(), "vk_login:"+state, jx.M{"verifier": verifier, "uid": c.U.ID, "session": b64url(sessionHash[:]),"client_id":c.A.VKOAuthClientID()}, 10*time.Minute); err != nil {
		return nil, err
	}
	challenge := sha256.Sum256([]byte(verifier))
	q := url.Values{"response_type":{"code"},"client_id":{c.A.VKOAuthClientID()},"redirect_uri":{c.A.VKOAuthRedirectURI()},"state":{state},"code_challenge":{b64url(challenge[:])},"code_challenge_method":{"S256"},"lang_id":{"0"}}
	return jx.M{"url":"https://id.vk.ru/authorize?"+q.Encode(),"app": c.A.VKOAuthClientID(), "redirect_url": c.A.VKOAuthRedirectURI(), "state": state, "code_challenge": b64url(challenge[:])}, nil
}

func vkLoginCallback(c *Ctx, cb map[string]string) (any, error) {
	ctx := c.R.Context()
	// Consume atomically: a code and state may only be used once.
	var raw []byte
	if c.U==nil||c.SID==""{return vkRedirect(c,"error")}
	hash := sha256.Sum256([]byte(c.SID))
	err := c.A.DB.Pool.QueryRow(ctx, `DELETE FROM kv WHERE key=$1 AND expires_at>$2 AND value->>'uid'=$3 AND value->>'session'=$4 RETURNING value`, "vk_login:"+cb["state"], now(),c.U.ID,b64url(hash[:])).Scan(&raw)
	saved := jx.Unmarshal(raw)
	if err != nil || c.U == nil || jx.Str(saved, "uid") != c.U.ID || jx.Str(saved, "session") != b64url(hash[:]) || cb["code"] == "" || cb["device_id"] == "" || jx.Str(saved,"client_id")!=c.A.VKOAuthClientID() {
		return vkRedirect(c, "error")
	}
	token, err := c.A.VKOAuthToken(cb["code"], jx.Str(saved, "verifier"), cb["device_id"], cb["state"])
	if err != nil {
		return vkRedirect(c, "error")
	}
	vkID := jx.Str(token, "user_id")
	if !regexp.MustCompile(`^[1-9][0-9]{0,19}$`).MatchString(vkID) {
		return vkRedirect(c, "error")
	}
	sid, err := c.A.CompleteSocialLogin(ctx,c.U.ID,c.SID,"vk",vkID,"","")
	if err != nil {
		return vkRedirect(c, "error")
	}
	c.setSessionCookie(sid)
	return vkRedirect(c, "signed_in")
}

func vkOAuthCallback(c *Ctx) (any, error) {
	q := c.R.URL.Query()
	cb := map[string]string{"state": q.Get("state"), "code": q.Get("code"), "device_id": q.Get("device_id")}
	var payload map[string]any
	if json.Unmarshal([]byte(q.Get("payload")), &payload) == nil {
		for k := range cb {
			if v := jx.Str(payload, k); v != "" {
				cb[k] = v
			}
		}
	}
	ctx := c.R.Context()
	if posta.KV(c.A, ctx, "vk_login:"+cb["state"], jx.M(nil)) != nil {
		return vkLoginCallback(c, cb)
	}
	if c.U==nil||c.Guest||c.SID==""{return vkRedirect(c,"error")}
	hash:=sha256.Sum256([]byte(c.SID))
	var raw []byte
	if err:=c.A.DB.Pool.QueryRow(ctx,`DELETE FROM kv WHERE key=$1 AND expires_at>$2 AND value->>'uid'=$3 AND value->>'session'=$4 RETURNING value`,"vk_oauth:"+cb["state"],now(),c.U.ID,b64url(hash[:])).Scan(&raw);err!=nil{return vkRedirect(c,"error")}
	saved:=jx.Unmarshal(raw)
	if saved == nil || cb["code"] == "" || cb["device_id"] == "" || !c.A.VKOAuthConfigured() {
		return vkRedirect(c, "error")
	}
	uid := jx.Str(saved, "uid")
	if !posta.IsValidUserID(uid) {
		return vkRedirect(c, "error")
	}
	userCtx := c.A.User(ctx, uid, nil).Ctx
	if err := c.A.VKOAuthExchange(userCtx, cb["code"], jx.Str(saved, "verifier"), cb["device_id"], cb["state"]); err != nil {
		return vkRedirect(c, "error")
	}
	return vkRedirect(c, "connected")
}
