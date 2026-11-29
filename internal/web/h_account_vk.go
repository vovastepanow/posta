package web

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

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
	c.A.KVSet(c.R.Context(), "vk_oauth:"+state, jx.M{"verifier": verifier, "uid": c.U.ID, "at": now()}, 10*time.Minute)
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{"response_type": {"code"}, "client_id": {c.A.Cfg.VKClientID}, "redirect_uri": {c.A.VKOAuthRedirectURI()}, "state": {state},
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
	if err := c.A.KVSet(c.R.Context(), "vk_login:"+state, jx.M{"verifier": verifier, "uid": c.U.ID, "session": b64url(sessionHash[:])}, 10*time.Minute); err != nil {
		return nil, err
	}
	challenge := sha256.Sum256([]byte(verifier))
	return jx.M{"app": c.A.Cfg.VKClientID, "redirect_url": c.A.VKOAuthRedirectURI(), "state": state, "code_challenge": b64url(challenge[:])}, nil
}

func vkLoginCallback(c *Ctx, cb map[string]string) (any, error) {
	ctx := c.R.Context()
	// Consume atomically: a code and state may only be used once.
	var raw []byte
	err := c.A.DB.Pool.QueryRow(ctx, `DELETE FROM kv WHERE key = $1 AND (expires_at = 0 OR expires_at > $2) RETURNING value`, "vk_login:"+cb["state"], now()).Scan(&raw)
	saved := jx.Unmarshal(raw)
	hash := sha256.Sum256([]byte(c.SID))
	if err != nil || c.U == nil || jx.Str(saved, "uid") != c.U.ID || jx.Str(saved, "session") != b64url(hash[:]) || cb["code"] == "" || cb["device_id"] == "" {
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
	var owner string
	err = c.A.DB.Pool.QueryRow(ctx, `SELECT id FROM users WHERE vk_id = $1`, vkID).Scan(&owner)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			return vkRedirect(c, "error")
		}
		if !c.A.TBool("registration") && !c.A.UserHasIdentity(ctx, c.U.ID) {
			return vkRedirect(c, "error")
		}
		tag, e := c.A.DB.Pool.Exec(ctx, `UPDATE users SET vk_id = $1 WHERE id = $2 AND (vk_id IS NULL OR vk_id = $1)`, vkID, c.U.ID)
		if e != nil || tag.RowsAffected() != 1 {
			return vkRedirect(c, "error")
		}
		owner = c.U.ID
	}
	sid, err := c.A.LoginSwitch(ctx, c.U.ID, c.SID, owner)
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
	saved := posta.KV(c.A, ctx, "vk_oauth:"+cb["state"], jx.M(nil))
	c.A.KVDelete(ctx, "vk_oauth:"+cb["state"])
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
