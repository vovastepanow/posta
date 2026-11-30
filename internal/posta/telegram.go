package posta

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"posta/internal/config"
	"posta/internal/jx"
)

// ---- Bot API ----

func telegramErrorText(data jx.M, status int) string {
	d := strings.ToLower(jx.Str(data, "description"))
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(d, w) {
				return true
			}
		}
		return false
	}
	retry := jx.Int(jx.Map(data, "parameters"), "retry_after")
	switch {
	case status == 401 || has("unauthorized"):
		return "Токен бота недействителен: подключите Telegram заново в «Личном кабинете»."
	case has("chat not found"):
		return "Telegram не нашёл канал: проверьте, что бот добавлен в канал."
	case has("not a member", "was kicked", "bot was blocked"):
		return "Бот не состоит в канале или удалён из него: добавьте его администратором."
	case has("not enough rights", "have no rights", "need administrator rights"):
		return "У бота нет права публиковать в канале: сделайте его администратором с правом «Публикация сообщений»."
	case status == 413 || has("too big"):
		return "Файл слишком большой для Telegram."
	case status == 429 || has("too many requests"):
		if retry > 0 {
			return fmt.Sprintf("Telegram просит подождать %d с перед следующей отправкой.", retry)
		}
		return "Telegram просит подождать перед следующей отправкой."
	case has("wrong file", "wrong type"):
		return "Telegram не принял файл: проверьте формат (фото JPEG/PNG, видео MP4)."
	}
	if jx.Str(data, "description") != "" {
		return "Telegram: " + jx.Str(data, "description")
	}
	return fmt.Sprintf("Telegram: ответ не распознан (HTTP %d)", status)
}

// ---- Прогресс отправки (в памяти; браузер опрашивает отдельным запросом) ----

var publishProgress = struct {
	sync.Mutex
	m map[string]jx.M
}{m: map[string]jx.M{}}

var progressIDRe = regexp.MustCompile(`^[a-f0-9]{32}$`)

// PublishProgressSet — этап и процент отправки (id приходит от браузера).
func PublishProgressSet(id, stage string, percent *float64) {
	if !progressIDRe.MatchString(id) {
		return
	}
	var p any
	if percent != nil {
		p = int(min(100, max(0, *percent)) + 0.5)
	}
	publishProgress.Lock()
	publishProgress.m[id] = jx.M{"stage": stage, "percent": p, "at": now()}
	publishProgress.Unlock()
}

func PublishProgressGet(id string) jx.M {
	publishProgress.Lock()
	defer publishProgress.Unlock()
	p := publishProgress.m[id]
	if p != nil && now()-jx.Int(p, "at") > 600 {
		delete(publishProgress.m, id)
		return nil
	}
	return p
}

type progressFn func(stage string, percent *float64)

func noProgress(string, *float64) {}

type countingReader struct {
	r        io.Reader
	n, total int64
	on       func(float64)
	last     time.Time
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	if c.on != nil && c.total > 0 && time.Since(c.last) > 300*time.Millisecond {
		c.last = time.Now()
		c.on(float64(c.n) / float64(c.total) * 100)
	}
	return n, err
}

func telegramAPIBase() string {
	if b := os.Getenv("POSTA_TELEGRAM_API"); b != "" {
		return b
	}
	return "https://api.telegram.org/bot"
}

// TelegramBotRequest — POST к Bot API; files — [поле → путь], уходят multipart.
func (a *App) TelegramBotRequest(ctx context.Context, token, method string, fields map[string]string, files map[string]string, timeout time.Duration, onUpload func(float64)) (json.RawMessage, error) {
	if timeout == 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var body io.Reader
	contentType := "application/x-www-form-urlencoded"
	if len(files) > 0 {
		pr, pw := io.Pipe()
		mw := multipart.NewWriter(pw)
		contentType = mw.FormDataContentType()
		var total int64
		for _, path := range files {
			if st, err := os.Stat(path); err == nil {
				total += st.Size()
			}
		}
		go func() {
			for k, v := range fields {
				mw.WriteField(k, v)
			}
			for name, path := range files {
				f, err := os.Open(path)
				if err != nil {
					pw.CloseWithError(err)
					return
				}
				part, _ := mw.CreateFormFile(name, filepath.Base(path))
				io.Copy(part, f)
				f.Close()
			}
			mw.Close()
			pw.Close()
		}()
		body = &countingReader{r: pr, total: total, on: onUpload}
	} else {
		form := make([]string, 0, len(fields))
		for k, v := range fields {
			form = append(form, url.QueryEscape(k)+"="+url.QueryEscape(v))
		}
		body = strings.NewReader(strings.Join(form, "&"))
	}
	req, _ := http.NewRequestWithContext(ctx, "POST", telegramAPIBase()+token+"/"+method, body)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("User-Agent", HTTPUA)
	resp, err := (&http.Client{Transport: a.directHTTPClient().Transport}).Do(req)
	if err != nil {
		// net/http errors contain the request URL including the bot token.
		if strings.HasPrefix(method, "send") {
			return nil, uncertainPublish("Связь с Telegram прервалась.")
		}
		return nil, Bad("Telegram недоступен.")
	}
	defer resp.Body.Close()
	if onUpload != nil {
		onUpload(100)
	}
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	var data struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
	}
	decodeErr := json.Unmarshal(raw, &data)
	if strings.HasPrefix(method, "send") && (readErr != nil || decodeErr != nil || resp.StatusCode >= 500 || resp.StatusCode == 408 || (data.OK && len(data.Result) == 0)) {
		return nil, uncertainPublish("Telegram не подтвердил результат отправки.")
	}
	if readErr != nil || decodeErr != nil || !data.OK {
		return nil, Bad("%s", telegramErrorText(jx.Unmarshal(raw), resp.StatusCode))
	}
	return data.Result, nil
}

// TelegramConnection — канал Telegram пользователя (по id или по умолчанию) с токеном бота; nil — нет.
func (u *U) TelegramConnection(channelID string) *Channel {
	var c *Channel
	if channelID != "" {
		c = u.Channel(channelID)
	} else if l := u.TelegramChannels(); len(l) > 0 {
		c = l[0]
	}
	if c == nil || c.Token == "" {
		return nil
	}
	return c
}

// ChannelForPost — канал для отправки: любая соцсеть по id, без id — Telegram по умолчанию.
func (a *App) ChannelForPost(ctx context.Context, uid, channelID string) *Channel {
	u := a.User(ctx, uid, nil)
	var c *Channel
	if channelID != "" {
		c = u.Channel(channelID)
	} else {
		c = u.TelegramConnection("")
	}
	if c == nil || len(c.Secrets) == 0 {
		return nil
	}
	return c
}

func (u *U) ChannelOverLimit(chatID int64) bool {
	chs := u.Channels()
	for _, c := range chs {
		if c.ChatID == chatID {
			return false
		}
	}
	return len(chs) >= int(jx.Int(u.BillingLimits(), "channels"))
}

// ChannelConnectDenied — отказ подключить канал по тарифу (только при включённых лимитах).
func (u *U) ChannelConnectDenied(chatID int64) string {
	if !u.TBool("billing_enforce") || !u.ChannelOverLimit(chatID) {
		return ""
	}
	l := u.BillingLimits()
	return fmt.Sprintf("На тарифе «%s» можно подключить каналов: %d. Больше — в «Тариф и баланс».", jx.Str(l, "title"), jx.Int(l, "channels"))
}

func (u *U) ChannelDeleteDenied(channelID string) string {
	def := ""
	if l := u.TelegramChannels(); len(l) > 0 {
		def = l[0].ID
	}
	for _, e := range u.Outbox() {
		ch := jx.Str(e, "channel")
		if ch == "" {
			ch = def
		}
		if contains([]string{"telegram", "queued", "sending", "failed"}, jx.Str(e, "status")) && ch == channelID {
			return "У канала есть отложенные посты: сначала отмените их в очереди."
		}
	}
	return ""
}

// PublishChannelResolve — канал для публикации или ошибка со статусом.
func (u *U) PublishChannelResolve(channelID string) (*Channel, error) {
	if channelID == "" {
		if c := u.TelegramConnection(""); c != nil {
			return c, nil
		}
		return nil, &Error{409, "Telegram не подключён: подключите бота и канал в «Личном кабинете» → «Соцсети»."}
	}
	list := u.Channels()
	for i, c := range list {
		if c.ID != channelID {
			continue
		}
		if len(c.Secrets) == 0 {
			break
		}
		if u.TBool("billing_enforce") {
			l := u.BillingLimits()
			if i >= int(jx.Int(l, "channels")) {
				return nil, &Error{402, fmt.Sprintf("Канал за пределами тарифа: на тарифе «%s» публиковать можно в первые %d канала по порядку.", jx.Str(l, "title"), jx.Int(l, "channels"))}
			}
		}
		return c, nil
	}
	return nil, NotFound("Канал не найден: обновите страницу.")
}

func (u *U) TelegramChannelFields(channelID string) jx.M {
	var c *Channel
	if channelID != "" {
		c = u.Channel(channelID)
	} else if l := u.TelegramChannels(); len(l) > 0 {
		c = l[0]
	}
	if c == nil {
		return jx.M{"channel": "", "channel_title": ""}
	}
	return jx.M{"channel": c.ID, "channel_title": c.ChatTitle}
}

// ---- Лимит видео: документация (50 МБ бот, 2 ГБ аккаунт) уточняется ответами Telegram ----

type videoLimit struct{ Default, OKMax, FailMin int64 }

func (a *App) telegramVideoLimit(route string) videoLimit {
	if route == "" {
		route = "bot"
	}
	var state map[string]map[string]map[string]int64
	a.KVGet(a.ctxOrBg(), "telegram_limits", &state)
	k := state[route]["video"]
	def := config.TelegramLimitDefaults[route]
	if def == 0 {
		def = config.TelegramLimitDefaults["bot"]
	}
	return videoLimit{def, k["ok_max"], k["fail_min"]}
}

// TelegramVideoVerdict — ok | risky (больше известного — пробуем) | blocked.
func (a *App) TelegramVideoVerdict(size int64, route string) string {
	l := a.telegramVideoLimit(route)
	if l.FailMin > 0 && size >= l.FailMin {
		return "blocked"
	}
	if size <= max(l.Default, l.OKMax) {
		return "ok"
	}
	if size <= config.TelegramUploadMaxBytes {
		return "risky"
	}
	return "blocked"
}

func (a *App) TelegramVideoLimitText(size int64, route string) string {
	l := a.telegramVideoLimit(route)
	known := max(l.Default, l.OKMax)
	if l.FailMin > 0 {
		known = l.FailMin - 1
	}
	if size > config.TelegramUploadMaxBytes && size > known {
		return fmt.Sprintf("весит %.0f МБ, а приложение загружает не больше %d МБ", float64(size)/(1<<20), config.TelegramUploadMaxBytes>>20)
	}
	return fmt.Sprintf("весит %.0f МБ, Telegram принимает до %.0f МБ", float64(size)/(1<<20), float64(known)/(1<<20))
}

func (a *App) telegramVideoLimitLearn(size int64, accepted bool, route string) {
	if size <= 0 {
		return
	}
	if route == "" {
		route = "bot"
	}
	l := a.telegramVideoLimit(route)
	if accepted && size <= l.OKMax && (l.FailMin == 0 || size < l.FailMin) {
		return
	}
	KVUpdate(a, a.ctxOrBg(), "telegram_limits", 0, func(st map[string]map[string]map[string]int64, _ bool) *map[string]map[string]map[string]int64 {
		if st == nil {
			st = map[string]map[string]map[string]int64{}
		}
		if st[route] == nil {
			st[route] = map[string]map[string]int64{}
		}
		e := st[route]["video"]
		if e == nil {
			e = map[string]int64{}
		}
		if accepted {
			e["ok_max"] = max(e["ok_max"], size)
			if e["fail_min"] > 0 && size >= e["fail_min"] {
				e["fail_min"] = 0
			}
		} else {
			if e["fail_min"] > 0 {
				e["fail_min"] = min(e["fail_min"], size)
			} else {
				e["fail_min"] = size
			}
			if e["ok_max"] >= e["fail_min"] {
				e["ok_max"] = e["fail_min"] - 1
			}
		}
		e["updated"] = now()
		st[route]["video"] = e
		return &st
	})
}
