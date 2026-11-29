package posta

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"posta/internal/ch"
	"posta/internal/config"
	"posta/internal/jx"
)

// ---- Отправка ----

var supergroupRe = regexp.MustCompile(`^-100(\d+)$`)

func TelegramMessageURL(c *Channel, id int) string {
	if c.ChatUsername != "" {
		return fmt.Sprintf("https://t.me/%s/%d", c.ChatUsername, id)
	}
	if m := supergroupRe.FindStringSubmatch(strconv.FormatInt(c.ChatID, 10)); m != nil {
		return fmt.Sprintf("https://t.me/c/%s/%d", m[1], id)
	}
	return ""
}

func TelegramCheckText(text string, mediaCount int) error {
	limit := config.TelegramTextLimit
	if mediaCount > 0 {
		limit = config.TelegramCaptionLimit
	}
	if n := runeLen(text); n > limit {
		suffix := "."
		if mediaCount > 0 {
			suffix = " (подпись к медиа)."
		}
		return Bad("Текст длиннее лимита Telegram: %d из %d%s", n, limit, suffix)
	}
	if mediaCount == 0 && strings.TrimSpace(text) == "" {
		return Bad("Добавьте медиа или текст.")
	}
	return nil
}

type SentResult struct {
	MessageIDs  []int
	ExternalIDs []string
	URL        string
	Skipped    []string
	MediaKept  []Prepared
	Warning string
	CommentID string
}

// telegramAttachmentCheck rejects unsupported album combinations without dropping files.
// Audio/document albums must consist entirely of the same kind.
func telegramAttachmentCheck(prepared []Prepared) error {
	for _, f := range prepared {
		switch f.Kind {
		case "photo", "video", "animation":
		case "voice","sticker","video_note":
			if len(prepared)!=1{return Bad("Голосовое сообщение, стикер и видеокружок Telegram отправляются отдельно.")}
		case "audio", "document":
			for _, other := range prepared {
				if other.Kind != f.Kind {
					return Bad("Аудио и документы Telegram нельзя смешивать с другими видами вложений в одном альбоме.")
				}
			}
		default:
			return Bad("Неизвестный вид вложения Telegram.")
		}
	}
	return nil
}

// TelegramPublishPrepared — отправка поста ботом.
func (a *App) TelegramPublishPrepared(ctx context.Context, c *Channel, text string, prepared []Prepared, progress progressFn, extra ...jx.M) (*SentResult, error) {
	if c.Token == "" || c.ChatID == 0 {
		return nil, Bad("Telegram не подключён: подключите бота и канал в «Личном кабинете».")
	}
	if err := telegramAttachmentCheck(prepared); err != nil {
		return nil, err
	}
	var rawExtra jx.M
	if len(extra)>0{rawExtra=extra[0]}
	extras,extraErr:=PublishExtrasCheck("telegram",text,PreparedKinds(prepared),nil,rawExtra)
	if extraErr!=nil{return nil,extraErr}
 if err:=CheckVideoCovers("telegram",prepared,extras);err!=nil{return nil,err}
	if !PostExtrasStandalone(extras){if err:=TelegramMediaTextCheck(text,PreparedKinds(prepared));err!=nil{return nil,err}}
	if progress == nil {
		progress = noProgress
	}
	var biggest int64
	for _, f := range prepared {
		if f.Kind == "video" {
			if st, err := os.Stat(f.Path); err == nil {
				biggest = max(biggest, st.Size())
			}
		}
	}
	styled:=jx.Bool(extras,"styled_text")
	if styled{text=publishStyledHTML(text)}
	chat := strconv.FormatInt(c.ChatID, 10)
	onUpload := func(p float64) {
		if p < 100 {
			progress("Отправка в Telegram", &p)
		} else {
			progress("Telegram обрабатывает видео…", nil)
		}
	}
	var raw json.RawMessage
	var err error
	switch len(prepared) {
	case 0:
		method,fields:=telegramStandaloneFields(extras)
		if method==""{
			method="sendMessage";fields=map[string]string{"text":text,"disable_web_page_preview":"true"}
			if styled{fields["parse_mode"]="HTML"}
			if jx.Str(extras,"preview")=="on"{fields["disable_web_page_preview"]="false"}
		}
		fields["chat_id"]=chat
		telegramExtraFields(fields,extras)
		raw, err = a.TelegramBotRequest(ctx, c.Token, method, fields, nil, 60*time.Second, nil)
		raw = json.RawMessage("[" + string(raw) + "]")
	case 1:
		f := prepared[0]
		method := map[string]string{"photo": "sendPhoto", "animation": "sendAnimation", "video": "sendVideo", "audio": "sendAudio", "document": "sendDocument", "voice":"sendVoice","sticker":"sendSticker","video_note":"sendVideoNote"}[f.Kind]
		fields := map[string]string{"chat_id": chat}
		telegramExtraFields(fields,extras)
		if jx.Bool(extras,"spoiler"){fields["has_spoiler"]="true"}
		if text != "" {
			fields["caption"] = text
			if styled{fields["parse_mode"]="HTML"}
		}
		if (f.Kind == "audio" || f.Kind=="voice") && f.Duration > 0 {
			fields["duration"] = strconv.Itoa(f.Duration)
		}
		if f.Kind=="video_note"{fields["duration"]=strconv.Itoa(f.Duration);fields["length"]=strconv.Itoa(f.Width)}
		if f.Kind == "video" {
			fields["supports_streaming"] = "true"
			fields["width"], fields["height"], fields["duration"] = strconv.Itoa(f.Width), strconv.Itoa(f.Height), strconv.Itoa(f.Duration)
		}
		files:=map[string]string{f.Kind:f.Path};if f.CoverPath!=""{fields["cover"]="attach://video_cover";files["video_cover"]=f.CoverPath}
 raw, err = a.TelegramBotRequest(ctx, c.Token, method, fields, files, 10*time.Minute, onUpload)
		raw = json.RawMessage("[" + string(raw) + "]")
	default:
		var media []jx.M
		files := map[string]string{}
		for i, f := range prepared {
			m := jx.M{"type": "photo", "media": fmt.Sprintf("attach://file%d", i)}
			if f.Kind == "video" {
				m["type"], m["supports_streaming"], m["width"], m["height"], m["duration"] = "video", true, f.Width, f.Height, f.Duration
			} else if f.Kind == "audio" || f.Kind == "document" {
				m["type"] = f.Kind
			}
			if jx.Bool(extras,"spoiler"){m["has_spoiler"]=true}
			if i == 0 && text != "" {
				m["caption"] = text
				if styled{m["parse_mode"]="HTML"}
			}
			media = append(media, m)
			files[fmt.Sprintf("file%d", i)] = f.Path
 if f.CoverPath!=""{key:=fmt.Sprintf("cover%d",i);m["cover"]="attach://"+key;files[key]=f.CoverPath}
		}
		fields:=map[string]string{"chat_id":chat,"media":string(jx.Marshal(media))}
		telegramExtraFields(fields,extras)
		raw, err = a.TelegramBotRequest(ctx, c.Token, "sendMediaGroup", fields, files, 10*time.Minute, onUpload)
	}
	if err != nil {
		if biggest > 0 && err.Error() == "Файл слишком большой для Telegram." {
			a.telegramVideoLimitLearn(biggest, false, "bot")
			return nil, Bad("Telegram не принял видео (%s). Лимит запомнен: такие видео приложение больше не предлагает.", a.TelegramVideoLimitText(biggest, "bot"))
		}
		return nil, err
	}
	a.telegramVideoLimitLearn(biggest, true, "bot")
	var msgs []struct {
		MessageID int `json:"message_id"`
	}
	if json.Unmarshal(raw, &msgs) != nil || len(msgs) != max(1, len(prepared)) {
		return nil, uncertainPublish("Telegram не подтвердил все сообщения.")
	}
	r := &SentResult{MediaKept: prepared}
	for _, m := range msgs {
		if m.MessageID <= 0 {
			return nil, uncertainPublish("Telegram не вернул корректный ID сообщения.")
		}
		r.MessageIDs = append(r.MessageIDs, m.MessageID)
	}
	if len(r.MessageIDs) > 0 {
		r.URL = TelegramMessageURL(c, r.MessageIDs[0])
	}
	return r, nil
}

// TelegramPollCheck — вопрос до 300 символов, 2–10 вариантов по 100.
func TelegramPollCheck(poll jx.M) (jx.M, error) {
	return NetworkPollCheck("telegram", poll)
}

func (a *App) TelegramPublishPoll(ctx context.Context, c *Channel, poll jx.M) (*SentResult, error) {
	if c.Token == "" || c.ChatID == 0 {
		return nil, Bad("Telegram не подключён: подключите бота и канал в «Личном кабинете».")
	}
	checked, err := TelegramPollCheck(poll)
	if err != nil {
		return nil, err
	}
	var options []jx.M
	for _, text := range jx.Strs(checked, "options") {
		options = append(options, jx.M{"text": text})
	}
	fields:=map[string]string{"chat_id":strconv.FormatInt(c.ChatID,10),"question":jx.Str(checked,"question"),"options":string(jx.Marshal(options)),"allows_multiple_answers":strconv.FormatBool(jx.Bool(checked,"multiple"))}
	if close:=jx.Int(checked,"close_minutes");close>0{fields["open_period"]=strconv.FormatInt(close*60,10)}
	if jx.Bool(checked,"quiz"){
		fields["type"]="quiz"
		for i,o:=range jx.Strs(checked,"options"){if o==jx.Str(checked,"correct_answer"){fields["correct_option_ids"]=fmt.Sprintf("[%d]",i);break}}
		if e:=jx.Str(checked,"explanation");e!=""{fields["explanation"]=e}
	}
	raw, err := a.TelegramBotRequest(ctx, c.Token, "sendPoll", fields, nil, 60*time.Second, nil)
	if err != nil {
		return nil, err
	}
	var m struct {
		MessageID int `json:"message_id"`
	}
	if json.Unmarshal(raw, &m) != nil || m.MessageID <= 0 {
		return nil, uncertainPublish("Telegram не вернул ID опроса.")
	}
	return &SentResult{MessageIDs: []int{m.MessageID}, URL: TelegramMessageURL(c, m.MessageID)}, nil
}

func TelegramPostSummary(text string, media int) jx.M {
	return jx.M{"text": trimRunes(strings.TrimSpace(text), 120), "media": media}
}

func MediaSourcesOf(media []jx.M) []string {
	out := []string{}
	for _, f := range media {
		if s := jx.Str(f, "src"); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func PreparedMaps(p []Prepared) []jx.M {
	out := []jx.M{}
	for _, f := range p {
		m:=jx.M{"kind": f.Kind, "name": f.Name, "src": f.Src, "path": f.Path, "width": f.Width, "height": f.Height, "duration": f.Duration};if f.CoverPath!=""{m["cover_path"]=f.CoverPath};out=append(out,m)
	}
	return out
}

func (u *U) TelegramLogPublished(entry jx.M) {
	if err := u.PublishedAdd(entry); err != nil {
		fmt.Printf("публикатор: не удалось сохранить журнал публикации: %v\n", err)
		return
	}
	u.publishedEvent(entry, "telegram")
}

func (u *U) publishedEvent(entry jx.M, platform string) {
	u.CH.Publish(ch.PublishEvent{TS: time.Now(), UserID: u.ID, ChannelID: jx.Str(entry, "channel"), Platform: platform, OK: jx.Str(entry, "status") == "ok",
		Error: jx.Str(entry, "error"), PostRef: jx.Str(entry, "url"), MediaCount: int(jx.Int(entry, "media")), Scheduled: jx.Int(entry, "scheduled_for") > 0})
}

// TelegramRecordNativePost — пост в «Отложенных» канала (через аккаунт): запись в очереди со статусом telegram.
func (u *U) TelegramRecordNativePost(text string, prepared []Prepared, publishAt int64, ids []int, channelID string, record string, sourceMeta jx.M) (string, error) {
	id := randHex(6)
	var media []jx.M
	for _, f := range prepared {
		media = append(media, jx.M{"kind": f.Kind, "name": f.Name, "src": f.Src, "duration": f.Duration})
	}
	thumb := u.PostThumbMake(PreparedMaps(prepared))
	post := jx.M{"id": id, "created_at": now(), "publish_at": publishAt, "text": text, "media": media, "status": "telegram", "tg_ids": ids,
		"attempts": 0, "error": "", "channel": channelID, "thumb_id": thumb, "source_key": jx.Str(sourceMeta, "source_key"), "topic": jx.Str(sourceMeta, "topic")}
	if record != "" {
		post["record"] = record
		post["repeat_identity"] = u.repeatQueueIdentity(record)
	}
	if _, err := u.OutboxUpdate(func(q []jx.M) []jx.M { return append(q, post) }); err != nil {
		return "", err
	}
	return id, nil
}

// TelegramSettleNativePosts moves elapsed Telegram-native records to the
// journal in one transaction. They remain explicitly unconfirmed until a
// separate channel history check establishes the remote result.
func (u *U) TelegramSettleNativePosts() {
	var entries []jx.M
	err := u.DB.Tx(u.Ctx, func(tx pgx.Tx) error {
		var locked int
		if err := tx.QueryRow(u.Ctx, `SELECT 1 FROM users WHERE id=$1 FOR NO KEY UPDATE`, u.ID).Scan(&locked); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		rows, err := tx.Query(u.Ctx, `SELECT data FROM outbox WHERE user_id=$1 AND status='telegram' AND publish_at<$2 ORDER BY publish_at,id FOR UPDATE`, u.ID, now()-120)
		if err != nil {
			return err
		}
		settled, err := decodeRows(rows)
		if err != nil {
			return err
		}
		for _, e := range settled {
			media := jx.Maps(e, "media")
			kind := ""
			if len(media) > 0 {
				kind = jx.Str(media[0], "kind")
			}
			entry := jx.Merge(TelegramPostSummary(jx.Str(e, "text"), len(media)),
				jx.M{"channel": jx.Str(e, "channel"), "channel_title": jx.Str(e, "channel_title"),
					"at": jx.Int(e, "publish_at"), "scheduled_for": jx.Int(e, "publish_at"), "url": "", "status": "ok", "error": "", "media_src": MediaSourcesOf(media),
					"thumb_id": jx.Str(e, "thumb_id"), "kind": kind, "source_key": jx.Str(e, "source_key"), "topic": jx.Str(e, "topic"),
					"record": jx.Str(e, "record"), "outbox_id": jx.Str(e, "id"), "source_unconfirmed": true})
			if err := u.publishedAddTx(tx, entry); err != nil {
				return err
			}
			if _, err := tx.Exec(u.Ctx, `DELETE FROM outbox WHERE user_id=$1 AND id=$2 AND status='telegram'`, u.ID, jx.Str(e, "id")); err != nil {
				return err
			}
			entries = append(entries, entry)
		}
		return nil
	})
	if err != nil {
		u.Log("Не удалось обновить журнал отложенных публикаций: %v", err)
		return
	}
	for _, e := range entries {
		u.publishedEvent(e, "telegram")
	}
}

func (u *U) TelegramUnqueuePost(postID string) bool {
	n, err := execCount(u, `DELETE FROM outbox WHERE user_id=$1 AND id=$2 AND status='telegram'`, u.ID, postID)
	return err == nil && n == 1
}
