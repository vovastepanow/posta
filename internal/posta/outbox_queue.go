package posta

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"posta/internal/jx"
)

// ---- Своя очередь публикаций: queued / sending / failed ----

var outboxRetryDelays = []int64{60, 300, 900}

const (
	outboxMaxAttempts    = 3
	outboxSendingTimeout = 900
)

var outboxFatal = []string{"was kicked", "chat not found", "forbidden", "not enough rights", "have no rights", "not a member", "bot was blocked",
	"токен бота недействителен", "бот не состоит", "telegram не нашёл канал", "нет права публиковать", "файл слишком большой",
	"telegram не принял файл", "файлы поста не найдены"}

// ErrNetworkRejected — отказ соцсети: повтор не исправит.
var ErrNetworkRejected = errors.New("соцсеть отклонила пост")

// ErrPublishUncertain means the remote side may already have published the
// post. Automatic retry is unsafe until the result is reconciled.
var ErrPublishUncertain = errors.New("результат публикации неизвестен")

func uncertainPublish(message string) error {
	return fmt.Errorf("%s Проверьте целевой канал перед повтором: %w", message, ErrPublishUncertain)
}

var postIDRe = regexp.MustCompile(`^[a-f0-9]{12}$`)

func (a *App) OutboxMediaDir(postID string) (string, error) {
	if !postIDRe.MatchString(postID) {
		return "", Bad("Некорректный номер поста.")
	}
	return filepath.Join(a.Cfg.DataDir, "outbox", postID), nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// outboxMediaMove — файлы поста — в папку поста (и из временной папки, и из кэша сайта).
func (a *App) outboxMediaMove(from, postID string, media []jx.M) ([]jx.M, error) {
	to, err := a.OutboxMediaDir(postID)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(to, 0o775); err != nil {
		return nil, Bad("Не удалось создать папку поста.")
	}
	var out []jx.M
	for i, f := range media {
		src := jx.Str(f, "path")
		if src == "" || !fileExists(src) {
			os.RemoveAll(to)
			return nil, Bad("Не удалось сохранить файлы поста: файл пропал до постановки.")
		}
		dest := filepath.Join(to, filepath.Base(src))
		if fileExists(dest) {
			dest = filepath.Join(to, fmt.Sprintf("%d-%s", i, filepath.Base(src)))
		}
		if err := copyFile(src, dest); err != nil {
			os.RemoveAll(to)
			return nil, Bad("Не удалось сохранить файлы поста.")
		}
		g := jx.Copy(f)
		g["path"] = dest
 if cover:=jx.Str(f,"cover_path");cover!=""{cd:=filepath.Join(to,fmt.Sprintf("cover-%d.jpg",i));if err:=copyFile(cover,cd);err!=nil{os.RemoveAll(to);return nil,Bad("Не удалось сохранить обложку видео.")};g["cover_path"]=cd}
		out = append(out, g)
	}
	if from != "" && strings.HasPrefix(from, os.TempDir()) {
		os.RemoveAll(from)
	}
	return out, nil
}

// PublishArticleInput — признак статьи для записи очереди.
func PublishArticleInput(raw any) jx.M {
	var in jx.M
	if s, ok := raw.(string); ok {
		in = jx.Unmarshal([]byte(s))
	} else {
		in = jx.ToMap(raw)
	}
	if in == nil || strings.TrimSpace(jx.Str(in, "title")) == "" {
		return nil
	}
	field := func(k string, n int) string {
		return trimRunes(strings.TrimSpace(tagRe.ReplaceAllString(jx.Str(in, k), "")), n)
	}
	return jx.M{"title": field("title", 300), "lead": field("lead", 400), "site": field("site", 100), "rubric": field("rubric", 100), "author": field("author", 100),
		"minutes": max(0, min(999, int(jx.Int(in, "minutes"))))}
}

// OutboxQueuePost — пост в нашу очередь: файлы переносятся в папку поста.
func (u *U) OutboxQueuePost(c *Channel, text string, prepared []Prepared, publishAt int64, slotAt *int64, work string, poll, article jx.M, group, record string, sourceMeta jx.M, extra ...jx.M) (jx.M, error) {
	if c.Platform==""||c.Platform=="telegram"{if err:=TelegramStandaloneMediaCheck(text,PreparedKinds(prepared));err!=nil{return nil,err}}
	if poll != nil {
		checked, err := u.ChannelPollCheck(c, poll)
		if err != nil {
			return nil, err
		}
		poll=checked
		text,err=PollContentText(c.Platform,text,len(prepared),poll)
		if err!=nil{return nil,err}
	}
	var rawExtra jx.M
	if len(extra)>0{rawExtra=extra[0]}
	extras,err:=PublishExtrasForChannel(c,text,PreparedKinds(prepared),poll,rawExtra)
	if err!=nil{return nil,err}
 if err:=CheckVideoCovers(c.Platform,prepared,extras);err!=nil{return nil,err}
	if c.Platform != "" && c.Platform != "telegram" && !PostExtrasStandalone(extras) {
		if err := u.NetworkPreparedPreflight(c.Platform, PollPreflightText(text,poll), prepared); err != nil {
			return nil, err
		}
	}
	id := randHex(6)
	media, err := u.outboxMediaMove(work, id, PreparedMaps(prepared))
	if err != nil {
		return nil, err
	}
	var slot any
	if slotAt != nil {
		slot = *slotAt
	}
	post := jx.M{"id": id, "created_at": now(), "publish_at": publishAt, "slot_at": slot, "slot": slotAt != nil, "channel": c.ID, "channel_title": c.ChatTitle,
		"text": PostCaptionClean(text), "media": media, "status": "queued", "attempts": 0, "error": "", "next_try_at": 0, "source_key": jx.Str(sourceMeta, "source_key"), "topic": jx.Str(sourceMeta, "topic")}
	if poll != nil {
		post["poll"] = poll
	}
	if extras!=nil{post["extras"]=extras}
	if article != nil {
		post["article"] = article
	}
	if group != "" {
		post["group"] = group
	}
	if record != "" {
		post["record"] = record
		post["repeat_identity"] = u.repeatQueueIdentity(record)
	}
	dir, _ := u.OutboxMediaDir(id)
	if !outboxMediaReady(post) {
		os.RemoveAll(dir)
		return nil, Bad("Не удалось сохранить файлы поста.")
	}
	post["thumb_id"] = u.PostThumbMake(media)
	busy := false
	if _, err := u.OutboxUpdate(func(q []jx.M) []jx.M {
		for _, existing := range q {
			if jx.Str(existing, "channel") != c.ID || jx.Str(existing, "status") == "failed" {
				continue
			}
			if slotAt != nil && outboxSlotOccupied(existing, *slotAt, publishAt) {
				busy = true
				return nil
			}
			if record != "" && jx.Str(existing, "record") == record && jx.Int(existing, "publish_at") == publishAt {
				busy = true
				return nil
			}
		}
		return append(q, post)
	}); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	if busy {
		os.RemoveAll(dir)
		return nil, Bad("Этот слот уже занят или запись уже запланирована. Обновите календарь.")
	}
	return jx.M{"scheduled": true, "id": id, "publish_at": publishAt, "native": false, "channel_title": c.ChatTitle}, nil
}

// outboxSlotOccupied checks both the displayed slot and actual send time,
// which can differ slightly because of scheduled jitter.
func outboxSlotOccupied(existing jx.M, slotAt, publishAt int64) bool {
	for _, at := range []int64{jx.Int(existing, "slot_at"), jx.Int(existing, "publish_at")} {
		if at <= 0 {
			continue
		}
		for _, target := range []int64{slotAt, publishAt} {
			if at >= target-schedBusySeconds && at <= target+schedBusySeconds {
				return true
			}
		}
	}
	return false
}

func (u *U) OutboxRemovePost(postID string) bool {
	n, _ := execCount(u, `DELETE FROM outbox WHERE id = $1 AND user_id = $2 AND status IN ('queued', 'failed')`, postID, u.ID)
	if n == 0 {
		return false
	}
	u.removeOutboxDirectory(u.Ctx, postID)
	return true
}

func execCount(u *U, sql string, args ...any) (int64, error) {
	tag, err := u.DB.Pool.Exec(u.Ctx, sql, args...)
	return tag.RowsAffected(), err
}

// OutboxDuplicatePost — копия поста очереди на другое время.
func (u *U) OutboxDuplicatePost(postID string, publishAt int64) (jx.M, error) {
	var src jx.M
	for _, e := range u.Outbox() {
		if jx.Str(e, "id") == postID && contains([]string{"queued", "failed"}, jx.Str(e, "status")) {
			src = e
		}
	}
	if src == nil {
		return nil, nil
	}
	id := randHex(6)
	from, _ := u.OutboxMediaDir(postID)
	to, _ := u.OutboxMediaDir(id)
	if err := os.MkdirAll(to, 0o775); err != nil {
		return nil, Bad("Не удалось создать папку поста.")
	}
	var media []jx.M
	for _, f := range jx.Maps(src, "media") {
		original := jx.Str(f, "path")
		dest := filepath.Join(to, fmt.Sprintf("media-%d%s", len(media), filepath.Ext(original)))
		if !outboxRegularFile(from, original) || copyFile(original, dest) != nil {
			os.RemoveAll(to)
			return nil, Bad("Не удалось скопировать файлы поста.")
		}
		g := jx.Copy(f)
		g["path"] = dest
		if cover := jx.Str(f, "cover_path"); cover != "" {
			// Cover and attachment namespaces must be disjoint even when
			// a source filename happens to match a later attachment.
			dest := filepath.Join(to, fmt.Sprintf("cover-%d%s", len(media), filepath.Ext(cover)))
			if !outboxRegularFile(from, cover) || copyFile(cover, dest) != nil {
				os.RemoveAll(to)
				return nil, Bad("Не удалось скопировать обложку видео.")
			}
			g["cover_path"] = dest
		}
		media = append(media, g)
	}
	cp := jx.Merge(src, jx.M{"id": id, "created_at": now(), "publish_at": publishAt, "slot_at": nil, "slot": false, "status": "queued", "attempts": 0, "error": "",
		"next_try_at": 0, "group": randHex(6), "media": media})
	delete(cp, "sending_at")
	delete(cp, "confirmed_receipt")
	copied := false
	if _, err := u.OutboxUpdate(func(q []jx.M) []jx.M {
		for _, current := range q {
			if jx.Str(current, "id") == postID && string(jx.Marshal(current)) == string(jx.Marshal(src)) {
				copied = true
				return append(q, cp)
			}
		}
		return nil
	}); err != nil {
		os.RemoveAll(to)
		return nil, err
	}
	if !copied {
		os.RemoveAll(to)
		return nil, Bad("Исходный пост изменился. Обновите календарь.")
	}
	return cp, nil
}

func outboxErrorIsFatal(e string) bool {
	t := strings.ToLower(e)
	for _, p := range outboxFatal {
		if strings.Contains(t, p) {
			return true
		}
	}
	return false
}

func (a *App) outboxRetryOrFail(ctx context.Context, postID, uid string, post jx.M, errText string, force bool) bool {
	attempts := max(1, int(jx.Int(post, "attempts")))
	failed := force || outboxErrorIsFatal(errText) || attempts >= outboxMaxAttempts
	// Compare the original claim when saving a retry or terminal failure.
	// A stale recovery pass must not overwrite a newer claim or a sent post.
	sendingAt, originalAttempts := jx.Str(post, "sending_at"), jx.Str(post, "attempts")
	post = jx.Copy(post)
	post["error"] = errText
	delete(post, "sending_at")
	status := "queued"
	if failed {
		status = "failed"
	} else {
		post["next_try_at"] = now() + outboxRetryDelays[attempts-1]
	}
	post["status"] = status
	tag, err := a.DB.Pool.Exec(ctx, `UPDATE outbox SET status=$1, publish_at=$2, data=$3 WHERE id=$4 AND user_id=$5 AND status='sending'
		AND COALESCE(data->>'sending_at','')=$6 AND COALESCE(data->>'attempts','')=$7
		AND NOT (data ? 'confirmed_receipt')`,
		status, jx.Int(post, "publish_at"), jx.Marshal(post), postID, uid, sendingAt, originalAttempts)
	if err != nil {
		fmt.Printf("публикатор: не удалось сохранить состояние очереди %s: %v\n", postID, err)
		return false
	}
	if tag.RowsAffected() != 1 {
		return false
	}
	if failed {
		a.outboxNotifyFailed(ctx, uid, post)
	}
	return failed
}

func (a *App) outboxFinishSent(ctx context.Context, postID, uid string, post jx.M, c *Channel, sent *SentResult) error {
	shown := jx.Maps(post, "media")
	if sent != nil && sent.MediaKept != nil {
		shown = PreparedMaps(sent.MediaKept)
	}
	u := a.User(ctx, uid, nil)
	identity := jx.Map(post, "repeat_identity")
	url,warning,commentID := "","",""
	var skipped []string
	if sent != nil {
		url, skipped = sent.URL, sent.Skipped
		warning,commentID=sent.Warning,sent.CommentID
	}
	var externalIDs []string
	if sent != nil {
		externalIDs = append(externalIDs, sent.ExternalIDs...)
		for _, id := range sent.MessageIDs {
			externalIDs = append(externalIDs, strconv.Itoa(id))
		}
	}
	entry := jx.Merge(TelegramPostSummary(PostExtrasSummary(PollPreflightText(jx.Str(post,"text"),jx.Map(post,"poll")),jx.Map(post,"extras")), len(shown)), jx.M{"at": now(), "scheduled_for": jx.Int(post, "publish_at"), "url": url, "status": "ok",
		"error": "", "warning":warning,"comment_id":commentID, "channel": c.ID, "channel_title": c.ChatTitle, "media_src": MediaSourcesOf(shown), "skipped": orStrs(skipped), "thumb_id": jx.Str(post, "thumb_id"), "source_key": jx.Str(post, "source_key"), "topic": jx.Str(post, "topic"), "record": jx.Str(post, "record"), "outbox_id": postID, "external_ids": orStrs(externalIDs)})
	// The remote API has already accepted the post. Never discard its
	// queue record or files until the local history commit succeeds.
	if err := a.DB.Tx(ctx, func(tx pgx.Tx) error {
		var locked int
		if err := tx.QueryRow(ctx, `SELECT 1 FROM users WHERE id=$1 FOR NO KEY UPDATE`, uid).Scan(&locked); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM outbox WHERE id=$1 AND user_id=$2 AND status='sending'
			AND COALESCE(data->>'sending_at','')=$3 AND COALESCE(data->>'attempts','')=$4`,
			postID, uid, jx.Str(post, "sending_at"), jx.Str(post, "attempts"))
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errSkip
		}
		if err := rememberRepeatKeys(ctx, tx, uid, jx.Strs(identity, "keys"), jx.Strs(identity, "hashes"), now()); err != nil {
			return err
		}
		return u.publishedAddTx(tx, entry)
	}); err != nil {
		return err
	}
	platform := c.Platform
	if platform == "" {
		platform = "telegram"
	}
	u.publishedEvent(entry, platform)
	a.removeOutboxDirectory(ctx, postID)
	return nil
}

func orStrs(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

func outboxMediaReady(post jx.M) bool {
	for _, f := range jx.Maps(post, "media") {
		if !fileExists(jx.Str(f, "path")) || (jx.Str(f,"cover_path")!=""&&!fileExists(jx.Str(f,"cover_path"))) {
			return false
		}
	}
	return true
}
