package web

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"posta/internal/config"
	"posta/internal/jx"
	"posta/internal/posta"
)

func init() {
	get("account_info", accountInfo)
	get("auth_status", func(c *Ctx) (any, error) {
		configured := c.A.TelegramOIDCConfigured(c.R.Context())
		var r jx.M
		if c.U != nil {
			r = c.A.AuthPublic(c.R.Context(), c.U.ID)
		} else {
			r = jx.M{"logged_in": false, "telegram": false, "login": "", "has_password": false, "sessions": 0, "tg_configured": configured, "vk_configured": c.A.VKOAuthConfigured()}
		}
		r["tg_configured"], r["configured"], r["registration"] = configured, configured, c.A.TBool("registration")
		r["required"] = publicAuthRequired(c.A.Cfg, c.R)
		r["guest"] = c.Guest
		r["owner"] = c.U != nil && !c.Guest && c.A.IsOwner(c.R.Context(), c.U.ID)
		return r, nil
	})
	post("guest_start", func(c *Ctx) (any, error) {
		if c.U != nil && (c.Guest || c.A.UserHasIdentity(c.R.Context(), c.U.ID)) { return ok(nil), nil }
		token, err := c.A.GuestStart(c.R.Context(), clientIP(c.R))
		if err != nil { return nil, err }
		c.setSessionCookie(token)
		return ok(nil), nil
	})
	post("password_login", func(c *Ctx) (any, error) {
		uid := ""
		if c.U != nil {
			uid = c.U.ID
		}
		_, sid, err := c.A.CredentialsLogin(c.R.Context(), uid, c.SID, c.Str("login"), c.Str("password"), clientIP(c.R))
		if err != nil {
			return nil, err
		}
		c.setSessionCookie(sid)
		return ok(nil), nil
	})
	post("password_register", func(c *Ctx) (any, error) {
		if c.U != nil && c.A.UserHasIdentity(c.R.Context(), c.U.ID) {
			return nil, fail(409, "Вы уже вошли. Сначала выйдите из профиля.")
		}
		guestID := ""
		if c.Guest { guestID = c.U.ID }
		sid, err := c.A.CredentialsRegister(c.R.Context(), c.Str("login"), c.Str("password"), clientIP(c.R), guestID)
		if err != nil {
			return nil, err
		}
		c.A.SessionDelete(c.R.Context(), c.SID)
		c.setSessionCookie(sid)
		return ok(nil), nil
	})
	post("credentials_save", func(c *Ctx) (any, error) {
		login, err := c.A.CredentialsSet(c.R.Context(), c.U.ID, c.SID, c.Str("login"), c.Str("password"), c.Str("current"), clientIP(c.R))
		if err != nil {
			return nil, err
		}
		return ok(jx.M{"login": login, "auth": c.A.AuthPublic(c.R.Context(), c.U.ID)}), nil
	})
	post("login_start", func(c *Ctx) (any, error) {
		return nil, fail(410, "Используйте официальный вход через Telegram.")
	})
	get("login_status", func(c *Ctx) (any, error) {
		token := c.Q("token")
		if c.U == nil || !regexp.MustCompile(`^[a-f0-9]{32}$`).MatchString(token) {
			return jx.M{"status": "expired"}, nil
		}
		st, sid, err := c.A.LoginStatus(c.R.Context(), c.U.ID, c.SID, token)
		if err != nil {
			return jx.M{"status": "expired"}, nil
		}
		if sid != "" {
			c.setSessionCookie(sid)
		}
		return jx.M{"status": st}, nil
	})
	post("logout", func(c *Ctx) (any, error) { return logout(c, false) })
	post("logout_all", func(c *Ctx) (any, error) { return logout(c, true) })

	get("vk_oauth_status", func(c *Ctx) (any, error) {
		t := c.A.VKTokensPublic(c.U.Ctx)
		return jx.M{"configured": c.A.VKOAuthConfigured(), "connected": jx.Bool(t, "connected"), "user_id": t["user_id"], "redirect_uri": c.A.VKOAuthRedirectURI()}, nil
	})
	post("vk_login_prepare", vkLoginPrepare)
	get("vk_oauth_start", vkOAuthStart)
	get("vk_oauth_callback", vkOAuthCallback)

	post("telegram_connect", telegramConnect)
	post("telegram_disconnect", func(c *Ctx) (any, error) {
		id := c.Str("channel")
		if id == "" {
			return nil, fail(400, "Не указан канал.")
		}
		if d := c.U.ChannelDeleteDenied(id); d != "" {
			return nil, fail(409, d)
		}
		if !c.U.ChannelDelete(id) {
			return nil, fail(404, "Такого канала нет.")
		}
		return ok(jx.M{"channels": channelsPublic(c)}), nil
	})
	post("telegram_channel_default", func(c *Ctx) (any, error) {
		if err := c.U.ChannelMakeDefault(c.Str("channel")); err != nil {
			return nil, err
		}
		return ok(jx.M{"channels": channelsPublic(c), "telegram": telegramPublic(c)}), nil
	})
	post("telegram_user_start", func(c *Ctx) (any, error) {
		if err := c.U.TelegramUserStart(c.In); err != nil {
			return nil, err
		}
		return ok(jx.M{"telegram_user": c.U.TelegramUserPublic()}), nil
	})
	post("telegram_user_resend", func(c *Ctx) (any, error) {
		if err := c.U.TelegramUserResend(); err != nil {
			return nil, err
		}
		return ok(jx.M{"telegram_user": c.U.TelegramUserPublic()}), nil
	})
	post("telegram_user_confirm", func(c *Ctx) (any, error) {
		needs, err := c.U.TelegramUserConfirm(c.In)
		if err != nil {
			return nil, err
		}
		if needs {
			return jx.M{"status": "needs_password"}, nil
		}
		return ok(jx.M{"telegram_user": c.U.TelegramUserPublic()}), nil
	})
	post("telegram_user_qr_start", func(c *Ctx) (any, error) {
		if err := c.U.TelegramUserQRStart(c.In); err != nil {
			return nil, err
		}
		return jx.M{"status": "waiting"}, nil
	})
	get("telegram_user_qr_status", func(c *Ctx) (any, error) {
		r := c.U.TelegramUserQRStatus()
		if jx.Str(r, "status") == "ok" {
			return ok(jx.M{"telegram_user": r["telegram_user"]}), nil
		}
		return r, nil
	})
	post("telegram_user_disconnect", func(c *Ctx) (any, error) {
		if err := c.U.TelegramUserDisconnect(); err != nil {
			return nil, err
		}
		return ok(jx.M{"telegram_user": c.U.TelegramUserPublic()}), nil
	})

	post("telegram_publish", publish)
	get("telegram_publish_progress", func(c *Ctx) (any, error) {
		p := posta.PublishProgressGet(c.Q("id"))
		if p == nil {
			return jx.M{"stage": nil}, nil
		}
		return jx.M{"stage": p["stage"], "percent": p["percent"]}, nil
	})
	post("telegram_retry", telegramRetry)
	post("telegram_reschedule", telegramReschedule)
	get("telegram_next_slot", func(c *Ctx) (any, error) {
		ch, err := c.U.PublishChannelResolve(c.Q("channel"))
		if err != nil {
			return nil, err
		}
		if len(jx.Map(posta.ChannelSchedule(ch), "slots")) == 0 {
			return jx.M{"none": true}, nil
		}
		if s := c.A.ChannelNextSlot(ch, now(), c.U.Outbox()); s != nil {
			return s, nil
		}
		return jx.M{"none": true}, nil
	})
	post("channel_schedule_save", func(c *Ctx) (any, error) {
		s := jx.Map(c.In, "schedule")
		if s == nil {
			return nil, fail(400, "Некорректное расписание.")
		}
		if _, err := c.U.ChannelScheduleSave(c.Str("channel"), s); err != nil {
			return nil, err
		}
		return ok(jx.M{"channels": channelsPublic(c)}), nil
	})
	post("channel_hashtags_save", func(c *Ctx) (any, error) {
		mode := c.Str("mode")
		if !contains(posta.ChannelHashtagModes, mode) {
			return nil, fail(400, "Неизвестный режим хэштегов.")
		}
		if c.U.Channel(c.Str("channel")) == nil {
			return nil, fail(400, "Такого канала нет.")
		}
		if err := c.U.ChannelUpdateField(c.Str("channel"), "hashtags", mode); err != nil {
			return nil, err
		}
		return ok(jx.M{"channels": channelsPublic(c)}), nil
	})
	get("hashtag_suggest", func(c *Ctx) (any, error) { return ok(jx.M{"tags": posta.HashtagSuggest(c.Q("q"), 12)}), nil })
	get("channel_style", func(c *Ctx) (any, error) {
		ch, err := styleChannel(c, c.Q("channel"))
		if err != nil {
			return nil, err
		}
		return ok(jx.M{"style": c.U.ChannelStylePublic(ch)}), nil
	})
	post("channel_style_learn", func(c *Ctx) (any, error) {
		ch, err := styleChannel(c, c.Str("channel"))
		if err != nil {
			return nil, err
		}
		started, err := c.U.ChannelStyleLearnAsync(ch.ID)
		if err != nil {
			return nil, err
		}
		return ok(jx.M{"started": started, "style": c.U.ChannelStylePublic(c.U.Channel(ch.ID))}), nil
	})
	post("channel_style_save", func(c *Ctx) (any, error) {
		ch, err := styleChannel(c, c.Str("channel"))
		if err != nil {
			return nil, err
		}
		if _, err := c.U.ChannelStyleSaveManual(ch.ID, c.Str("summary")); err != nil {
			return nil, err
		}
		return ok(jx.M{"style": c.U.ChannelStylePublic(c.U.Channel(ch.ID))}), nil
	})
	post("ai_caption", func(c *Ctx) (any, error) {
		id := c.Str("channel")
		if id != "preview" {
			ch, err := styleChannel(c,id)
			if err != nil {return nil,err}
			id=ch.ID
		}
		u, cancel := c.userDetached(5 * time.Minute)
		defer cancel()
		text, err := u.ChannelCaptionGenerate(id, jx.M{"description": c.In["description"], "original": c.In["original"], "current": c.In["current"]})
		if err != nil {
			return nil, err
		}
		return ok(jx.M{"text": text}), nil
	})
	post("news_excerpt", func(c *Ctx) (any, error) {
		u, cancel := c.userDetached(5 * time.Minute)
		defer cancel()
		text, err := u.NewsExcerpt(strings.TrimSpace(c.Str("url")))
		if err != nil {
			return nil, err
		}
		return ok(jx.M{"text": text}), nil
	})
	get("telegram_queue", telegramQueue)
	get("calendar", calendar)
	post("calendar_fill_plan", calendarFillPlan)
	post("calendar_fill_apply", func(c *Ctx) (any, error) {
		u, cancel := c.userDetached(15 * time.Minute)
		defer cancel()
		r, err := u.CalendarFillApply(jx.Maps(c.In, "items"))
		if err != nil {
			return nil, err
		}
		return ok(r), nil
	})
	post("calendar_check", func(c *Ctx) (any, error) {
		dup := c.A.CalendarDuplicateOf(jx.M{"image": c.Str("image"), "text": c.Str("text")}, c.Str("channel"), c.U.CalendarHistory(c.U.Outbox()), map[string]string{})
		return ok(jx.M{"duplicate": dup}), nil
	})
	post("hint_seen", func(c *Ctx) (any, error) {
		name := c.Str("name")
		if name != "calendar_v3" {
			return nil, fail(400, "Неизвестная подсказка.")
		}
		hints := jx.Map(c.U.Settings(), "hints")
		if hints == nil {
			hints = jx.M{}
		}
		hints[name] = now()
		return ok(jx.M{"hints_seen": hints}), c.U.SaveSettings(jx.M{"hints": hints})
	})
	post("telegram_duplicate", func(c *Ctx) (any, error) {
		id := c.Str("id")
		if !postIDRe.MatchString(id) {
			return nil, fail(400, "Некорректный номер поста.")
		}
		at := jx.Int(c.In, "publish_at")
		if err := checkPublishTime(c, at); err != nil {
			return nil, err
		}
		if d := c.U.BillingPostDenied(true); d != "" {
			return nil, fail(429, d)
		}
		cp, err := c.U.OutboxDuplicatePost(id, at)
		if err != nil {
			return nil, err
		}
		if cp == nil {
			return nil, fail(409, "Копировать можно только пост нашей очереди, который ждёт или не вышел.")
		}
		c.U.KickPublisher()
		return ok(jx.M{"id": cp["id"], "publish_at": at}), nil
	})
	get("post_thumb", func(c *Ctx) (any, error) {
		id := c.Q("id")
		if !c.U.ThumbOwned(id) {
			return nil, fail(404, "Нет такой миниатюры.")
		}
		c.serveFile(c.A.ThumbFile(id), "image/jpeg", "private, max-age=86400")
		return nil, nil
	})
	get("outbox_media", func(c *Ctx) (any, error) {
		id := c.Q("id")
		for _, e := range c.U.Outbox() {
			if jx.Str(e, "id") != id || jx.Str(e, "status") == "telegram" || !postIDRe.MatchString(id) {
				continue
			}
			media := jx.Maps(e, "media")
			index := 0
			if c.Q("index") != "" {
				var err error
				index, err = strconv.Atoi(c.Q("index"))
				if err != nil {
					break
				}
			}
			if index < 0 || index >= len(media) {
				break
			}
			dir, _ := c.A.OutboxMediaDir(id)
			key:="path";if c.Q("cover")=="1"{key="cover_path"};rawPath:=jx.Str(media[index],key);if rawPath==""{break};path:=filepath.Clean(rawPath)
			rel, err := filepath.Rel(dir, path)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
				break
			}
			if jx.Str(media[index], "kind") == "document" {
				c.W.Header().Set("Content-Disposition", "attachment")
				c.W.Header().Set("X-Content-Type-Options", "nosniff")
			}
			c.serveFile(path, "", "private, no-store")
			return nil, nil
		}
		return nil, fail(404, "Нет такого файла.")
	})
	get("outbox_edit_get", getOutboxEdit)
	post("outbox_edit_save", saveOutboxEdit)
	post("telegram_cancel", telegramCancel)

	get("model_status", modelStatus)
	post("model_control", modelControl)
	post("app_stop", func(c *Ctx) (any, error) {
		if !c.A.IsOwner(c.R.Context(), c.U.ID) {
			return nil, fail(404, "Неизвестное действие API.")
		}
		if t := c.Str("tab"); posta.IsValidTabID(t) {
			c.U.TabClose(t)
		}
		shared := c.A.SharedCollectionRunning()
		n := c.A.PauseAllParsers()
		if shared {
			n++
		}
		c.A.LLM.Ollama.UnloadAll(c.R.Context())
		remaining := len(c.A.RunningParsers())
		if c.A.SharedCollectionRunning() {
			remaining++
		}
		return ok(jx.M{"stopped": max(0, n-remaining), "stopping": remaining}), nil
	})

	get("billing_info", billingInfo)
	post("billing_buy", func(c *Ctx) (any, error) {
		plan, err := c.U.BillingBuy(c.Str("plan"), int(jx.Int(c.In, "channels")), int(jx.Int(c.In, "posts_per_day")))
		if err != nil {
			return nil, err
		}
		return ok(jx.M{"plan": plan, "balance": posta.KopToRub(c.A.BalanceKop(c.R.Context(), c.A.DB.Pool, c.U.ID))}), nil
	})
	post("referral_bind", func(c *Ctx) (any, error) {
		reason := c.U.ReferralBind(c.Str("code"))
		return ok(jx.M{"bound": reason == "", "message": reason}), nil
	})
	get("api_token_status", func(c *Ctx) (any, error) { return jx.M{"exists": c.U.APITokenExists()}, nil })
	post("api_token_create", func(c *Ctx) (any, error) { return ok(jx.M{"token": c.U.APITokenCreate()}), nil })
	post("api_token_revoke", func(c *Ctx) (any, error) { c.U.APITokenRevoke(); return ok(nil), nil })
	post("api_add_post", func(c *Ctx) (any, error) { return nil, fail(400, "Нужен токен API.") })
}

func (c *Ctx) setSessionCookie(token string) {
	New(c.A).setSession(c, token)
	c.SID = token
}

var postIDRe = regexp.MustCompile(`^[a-f0-9]{12}$`)

func logout(c *Ctx, all bool) (any, error) {
	ctx := c.R.Context()
	if !c.A.UserHasIdentity(ctx, c.U.ID) {
		return nil, fail(400, "Вы не вошли: выход сотрёт ваш анонимный профиль. Сначала задайте логин и пароль или войдите через Telegram.")
	}
	if all {
		c.A.SessionDeleteAll(ctx, c.U.ID)
	} else {
		c.A.SessionDelete(ctx, c.SID)
	}
	http.SetCookie(c.W, &http.Cookie{Name: config.SessionCookie, Value: "", Path: strings.TrimRight(c.A.Cfg.BasePath, "/") + "/", MaxAge: -1})
	if !publicAuthRequired(c.A.Cfg, c.R) && c.A.TBool("registration") {
		if t, err := c.A.SessionCreate(ctx, randUID()); err == nil {
			c.setSessionCookie(t)
		}
	}
	return ok(nil), nil
}

func accountInfo(c *Ctx) (any, error) {
	u := c.U
	var accountNumber int64
	if err := c.A.DB.Pool.QueryRow(c.R.Context(), `SELECT account_number FROM users WHERE id=$1`, u.ID).Scan(&accountNumber); err != nil {
		return nil, err
	}
	if c.Q("summary") == "1" {
		channels := []jx.M{}
		if list := u.TelegramChannels(); len(list) > 0 {
			channels = append(channels, jx.M{"title": list[0].ChatTitle})
		}
		return jx.M{"user_id": u.ID, "account_number": strconv.FormatInt(accountNumber, 10), "auth": c.A.AuthPublic(c.R.Context(), u.ID), "channels": channels}, nil
	}
	counts, err := accountHistoryCounts(c)
	if err != nil {
		return nil, err
	}
	files := []jx.M{}
	entries, _ := os.ReadDir(c.A.UserDir(u.ID))
	for _, e := range entries {
		if info, err := e.Info(); err == nil && !e.IsDir() {
			about := "Служебный файл"
			if strings.HasPrefix(e.Name(), "parser-") && strings.HasSuffix(e.Name(), ".log") {
				about = "Журнал вашего сборщика (то, что видно в «Журнале»)"
			}
			files = append(files, jx.M{"name": e.Name(), "size": info.Size(), "modified": info.ModTime().Unix(), "about": about})
		}
	}
	sort.Slice(files, func(i, j int) bool { return jx.Int(files[i], "size") > jx.Int(files[j], "size") })
	cookies := accountCookieDetails(c.R.Cookies())
	resources := newPublicationChannels(u.Channels())
	var telegram any
	if resources.connected() {
		telegram = telegramPublicChannel(resources.telegram[0])
	}
	var lastSeen int64
	c.A.DB.Pool.QueryRow(c.R.Context(), `SELECT last_seen FROM users WHERE id = $1`, u.ID).Scan(&lastSeen)
	return jx.M{"user_id": u.ID, "account_number": strconv.FormatInt(accountNumber, 10), "topic": u.CurrentTopic(), "last_seen": lastSeen, "pool": len(u.PoolTopicPositions(u.Pool())), "counts": counts, "files": files,
		"cookies": cookies, "session_keys": []string{}, "retention_days": 0, "exposed": []string{}, "fix_command": "", "telegram": telegram,
		"channels": telegramChannelsPublic(c, resources.telegram), "telegram_user": u.TelegramUserPublic(), "auth": c.A.AuthPublic(c.R.Context(), u.ID), "owner": c.A.IsOwner(c.R.Context(), u.ID)}, nil
}

// Never reflect cookie values into JavaScript, including unknown cookies
// that may also be HttpOnly. The browser can read its own visible values.
func accountCookieDetails(requestCookies []*http.Cookie) []jx.M {
	cookies := []jx.M{}
	info := map[string][2]string{config.SessionCookie: {"Ваша сессия: случайный ключ, по нему сайт узнаёт ваш профиль. ID профиля в ней нет.",
		strconv.Itoa(config.UserCookieDays) + " дней, продлевается при каждом заходе"}}
	for _, ck := range requestCookies {
		i, known := info[ck.Name]
		purpose, life := i[0], i[1]
		if !known {
			purpose, life = "Неизвестная кука: этот сайт её не ставит (её прислал браузер для этого адреса).", "—"
		}
		cookies = append(cookies, jx.M{"name": ck.Name, "known": known, "lifetime": life, "purpose": purpose, "http_only": ck.Name == config.SessionCookie})
	}
	return cookies
}

func accountHistoryCounts(c *Ctx) (jx.M, error) {
	counts := jx.M{}
	for _, coll := range config.HistoryCollections {
		counts[coll] = 0
	}
	rows, err := c.A.DB.Pool.Query(c.R.Context(), "SELECT collection, count(*) FROM history_items WHERE user_id = $1 GROUP BY collection", c.U.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var collection string
		var count int64
		if err := rows.Scan(&collection, &count); err != nil {
			return nil, err
		}
		if _, known := counts[collection]; known {
			counts[collection] = count
		}
	}
	return counts, rows.Err()
}

func telegramPublic(c *Ctx) any {
	return telegramPublicChannel(c.U.TelegramConnection(""))
}

func telegramPublicChannel(t *posta.Channel) any {
	if t == nil {
		return nil
	}
	tok := t.Token
	if r := []rune(tok); len(r) > 10 {
		tok = string(r[:6]) + "…" + string(r[len(r)-4:])
	}
	return jx.M{"bot": t.BotUsername, "chat_title": t.ChatTitle, "chat_username": t.ChatUsername, "chat_type": t.ChatType, "token": tok, "connected_at": t.ConnectedAt}
}

// channelsPublic — каналы Telegram без токенов; первый — канал по умолчанию.
func channelsPublic(c *Ctx) []jx.M {
	return telegramChannelsPublic(c, c.U.TelegramChannels())
}

func telegramChannelsPublic(c *Ctx, channels []*posta.Channel) []jx.M {
	out := []jx.M{}
	for i, ch := range channels {
		out = append(out, jx.M{"id": ch.ID, "title": ch.ChatTitle, "username": ch.ChatUsername, "bot_username": ch.BotUsername, "type": ch.ChatType,
			"connected_at": ch.ConnectedAt, "default": i == 0, "schedule": posta.ChannelSchedule(ch), "style": c.U.ChannelStylePublic(ch), "hashtags": ch.Hashtags})
	}
	return out
}

func styleChannel(c *Ctx, v string) (*posta.Channel, error) {
	if v == "" || v == "main" {
		l := c.U.TelegramChannels()
		if len(l) == 0 {
			return nil, fail(409, "Telegram-канал не подключён.")
		}
		return l[0], nil
	}
	ch := c.U.Channel(v)
	if ch == nil {
		return nil, fail(409, "Такого канала нет.")
	}
	return ch, nil
}
