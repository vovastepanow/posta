package posta

import (
	"os"
	"path/filepath"
	"strings"

	"posta/internal/config"
	"posta/internal/jx"
)

func calendarFillRecord(key string, pool []jx.M, h History) jx.M {
	if key == "" {
		return nil
	}
	lists := [][]jx.M{pool}
	for _, c := range config.ProposalCollections {
		lists = append(lists, h[c])
	}
	var found jx.M
	identity := ""
	for _, l := range lists {
		for _, r := range l {
			canonical := ContentItemKey(r)
			if canonical == "" || (canonical != key && ContentImageKey(r) != key) ||
				jx.Bool(r, "proposal_hidden") || jx.Bool(r, "content_deleted") {
				continue
			}
			if identity != "" && identity != canonical {
				// Old clients address a thumbnail. Never choose between
				// two distinct articles or videos with the same cover.
				return nil
			}
			if found == nil {
				found, identity = r, canonical
			}
		}
	}
	return found
}

// CalendarFillApply — каждый пост ставится той же подготовкой и очередью, что обычная публикация; частичный успех — не ошибка.
func (u *U) CalendarFillApply(items []jx.M) (jx.M, error) {
	if len(items) > FillMaxPosts {
		return nil, Bad("За раз ставится не больше %d постов.", FillMaxPosts)
	}
	posted, errs := []string{}, []jx.M{}
	pool, history := u.Pool(), u.History()
	for _, item := range items {
		at := jx.Int(item, "slot_at")
		group := randHex(6)
		chans := jx.Strs(item, "channels")
		if len(chans) == 0 {
			chans = []string{jx.Str(item, "channel")}
		}
		for _, cid := range uniqueStrings(chans) {
			id, err := u.fillOne(item, cid, at, group, pool, history)
			if err != nil {
				errs = append(errs, jx.M{"slot_at": at, "channel": cid, "error": err.Error()})
				continue
			}
			posted = append(posted, id)
		}
	}
	return jx.M{"posted": posted, "errors": errs}, nil
}

func (u *U) fillOne(item jx.M, cid string, at int64, group string, pool []jx.M, history History) (string, error) {
	if at < now()+minSecondsAhead {
		return "", Bad("Слот уже прошёл — выберите другой.")
	}
	c, err := u.PublishChannelResolve(cid)
	if err != nil {
		return "", err
	}
	key := jx.Str(item, "item_key")
	if key == "" {
		key = jx.Str(item, "image") // legacy clients
	}
	record := calendarFillRecord(key, pool, history)
	if record == nil {
		return "", NotFound("Запись больше не доступна или неоднозначна. Обновите календарь.")
	}
	key = ContentItemKey(record)
	if u.UARecordHidden(record) || (!u.AdultAllowed() && u.ContentIsAdult(record)) {
		return "", Bad("Публикация этого материала недоступна.")
	}
	text, items, extras, err := u.calendarPrepareOriginal(record, item, c)
	if err != nil {
		return "", err
	}
	for _, media := range items {
		if path := u.MediaPath(media.Src); path != "" && !u.CachedMediaAllowed(u.Ctx, u.ID, filepath.Base(path)) {
			return "", Bad("Файл недоступен для этого аккаунта.")
		}
	}
	if d := u.BillingPostDenied(true); d != "" {
		return "", Bad("%s", d)
	}
	limit := config.TelegramTextLimit
	if len(items) > 0 {
		limit = config.TelegramCaptionLimit
	}
	platform := c.Platform
	if platform == "" {
		platform = "telegram"
	}
	if platform != "telegram" {
		n, _ := u.NetworkFor(platform)
		if n == nil {
			return "", Bad("Неизвестная площадка.")
		}
		limit = NetworkTextLimit(n, len(items) > 0)
	}
	text = TextWithHashtags(text, u.ChannelHashtags(c, u.PostHashtags(record)), limit)
	if platform == "telegram" {
		if err := TelegramCheckText(text, len(items)); err != nil {
			return "", err
		}
	} else {
		var kinds []string
		for _, m := range items {
			kinds = append(kinds, m.Kind)
		}
		_, skipped, err := u.NetworkPreflight(platform, text, kinds)
		if err != nil {
			return "", err
		}
		if len(skipped) > 0 {
			return "", Bad("Не все файлы поддерживаются площадкой: откройте пост в редакторе.")
		}
	}
	work, err := TelegramWorkDir()
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)
	prepared, err := u.DeliveryPrepareMedia(platform,items, nil, work, "bot", nil, extras)
	if err != nil {
		return "", err
	}
	r, err := u.OutboxQueuePost(c, text, prepared, at, &at, work, nil, PublishArticleInput(record["article"]), group, key, jx.M{"source_key": ContentSourceKey(record), "topic": jx.Str(record, "topic")}, extras)
	if err != nil {
		return "", err
	}
	u.ContentMarkPosted(key)
	u.BillingPostUsed()
	u.KickPublisher()
	return jx.Str(r, "id"), nil
}

// calendarRecordMedia uses the real media, not the video thumbnail. Incomplete
// downloads are refused so a scheduled video cannot silently turn into a photo.
func (a *App) calendarRecordMedia(record jx.M) ([]MediaItem, error) {
	if jx.Bool(record, "media_incomplete") || jx.Bool(record, "text_incomplete") || jx.Bool(record, "video_unavailable") {
		return nil, Bad("Запись ещё не получена полностью. Обновите её перед публикацией.")
	}
	if jx.Str(record, "video_via") != "" && jx.Str(record, "video") == "" && a.MediaExisting(jx.Str(record, "video_local")) == "" {
		return nil, Bad("Видео ещё не загружено. Откройте пост и дождитесь загрузки.")
	}
	files := ContentGallery(record)
	if len(files) == 0 {
		files = []jx.M{record}
	}
	var items []MediaItem
	videoCount := 0
	for _, f := range files {
		video := jx.Str(f, "video")
		if local := a.MediaExisting(jx.Str(f, "video_local")); local != "" {
			video = local
		}
		if video != "" {
			if !strings.HasPrefix(video, "https://") && a.MediaExisting(video) == "" {
				return nil, Bad("Видео отсутствует в кэше. Восстановите файл перед публикацией.")
			}
			videoCount++
			items = append(items, MediaItem{Kind: "video", Src: video, Name: "видео"})
			continue
		}
		image := ContentImageKey(f)
		if local := a.MediaExisting(jx.Str(f, "image_local")); local != "" {
			image = local
		}
		if image != "" {
			if !strings.HasPrefix(image, "https://") && a.MediaExisting(image) == "" {
				return nil, Bad("Фото отсутствует в кэше. Восстановите файл перед публикацией.")
			}
			items = append(items, MediaItem{Kind: "image", Src: image, Name: "фото"})
		}
	}
	if jx.Int(record, "expected_video_count") > int64(videoCount) {
		return nil, Bad("Не все видео доступны. Восстановите альбом перед публикацией.")
	}
	if len(items) == 0 && !PostItemHasText(record) {
		return nil, Bad("В записи нет доступного текста или медиа.")
	}
	return items, nil
}

// Generic article extraction currently returns plain paragraphs without
// embedded media or links. Do not schedule those articles unattended.
func calendarRequiresEditor(record jx.M) bool {
	return calendarIsArticle(record) && calendarStructuredArticleURL(record) == ""
}
