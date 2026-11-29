package posta

import (
	"net"
	"net/url"
	"regexp"
	"strings"

	"posta/internal/jx"
)

// ContentImageKey — запись определяется адресом своей картинки (у видео — превью).
func ContentImageKey(item jx.M) string {
	if item == nil {
		return ""
	}
	if v, ok := item["image"]; ok && v != nil {
		s, _ := v.(string)
		return s
	}
	if imgs := jx.List(item, "images"); len(imgs) > 0 {
		s, _ := imgs[0].(string)
		return s
	}
	return ""
}

// ContentItemKey addresses a record, not just its poster. Keep photo keys
// compatible with older clients, but distinguish videos sharing a thumbnail.
func ContentItemKey(item jx.M) string {
	if item == nil {
		return ""
	}
	// A publisher may reuse its logo or cover across unrelated articles.
	// Use the original article identity, not that shared decoration.
	if len(jx.Map(item, "article")) > 0 || jx.Bool(item, "article_source") {
		if key := CandidatePostKey(item); key != "" {
			return key
		}
	}
	if PostItemHasVideo(item) || jx.Str(item, "video_via") != "" || jx.Bool(item, "video_unavailable") {
		// Use the stable post or page identity even after the worker replaces
		// the remote video with a local cache path.
		if key := CandidatePostKey(item); key != "" {
			return key
		}
		if page := jx.Str(item, "video_page"); page != "" {
			return "video:" + page
		}
		if video := jx.Str(item, "video"); video != "" {
			return "video:" + video
		}
		for _, f := range ContentGallery(item) {
			if video := jx.Str(f, "video"); video != "" {
				return "video:" + video
			}
		}
	}
	if key := ContentImageKey(item); key != "" {
		return key
	}
	if key := CandidatePostKey(item); key != "" {
		return key
	}
	if key := CandidateTextKey(item); key != "" {
		return key
	}
	if jx.Bool(item, "text_post") {
		if text := strings.TrimSpace(jx.Str(item, "text")); text != "" && text != EmptyPostText {
			return "short:" + repeatDigest(text)
		}
	}
	return ""
}

// Old queue entries stored a thumbnail instead of the record key. Only
// resolve a legacy alias if it is unambiguous in the user's history.
func historyCanonicalKey(h History, key string) string {
	resolved := ""
	for _, item := range h.All() {
		canonical := ContentItemKey(item)
		if canonical == "" || (canonical != key && ContentImageKey(item) != key) {
			continue
		}
		if resolved != "" && resolved != canonical {
			return ""
		}
		resolved = canonical
	}
	return resolved
}

func PoolFindItem(pool []jx.M, key string) jx.M {
	if key == "" {
		return nil
	}
	for _, it := range pool {
		if ContentItemKey(it) == key {
			return it
		}
	}
	return nil
}

func PoolWithoutImage(pool []jx.M, key string) []jx.M {
	out := []jx.M{}
	for _, it := range pool {
		if ContentItemKey(it) != key {
			out = append(out, it)
		}
	}
	return out
}

func ContentSourceKey(item jx.M) string {
	if k := jx.Str(item, "source_key"); k != "" {
		return k
	}
	if b := jx.Str(item, "board"); b != "" {
		return "dvach:" + b
	}
	return "source:" + strings.ToLower(jx.Str(item, "source"))
}

// ContentGallery — все файлы поста; пусто, если файл один.
func ContentGallery(item jx.M) []jx.M {
	var g []jx.M
	for _, f := range jx.Maps(item, "gallery") {
		img, v := jx.Str(f, "image"), jx.Str(f, "video")
		if img == "" && v == "" {
			continue
		}
		e := jx.M{"image": img, "video": v}
		for _, k := range []string{"image_local", "video_local"} {
			if s, ok := f[k].(string); ok && s != "" {
				e[k] = s
			}
		}
		g = append(g, e)
	}
	if len(g) > 1 {
		return g
	}
	return []jx.M{}
}

// ContentHistoryRecord — запись для истории оценок.
func (a *App) ContentHistoryRecord(item jx.M, complaintReason any) jx.M {
	rec := jx.M{"image": ContentImageKey(item), "text": jx.Str(item, "text"), "text_html": item["text_html"], "forwarded": item["forwarded"], "forwarded_from": item["forwarded_from"], "forwarded_url": item["forwarded_url"], "description": item["description"], "why_relevant": item["why_relevant"],
		"relevance": item["relevance"], "rating_assigned": item["rating"], "format": jx.Str(item, "format"), "tags": a.ContentTagsClean(item["tags"]),
		"entity": jx.Str(item, "entity"), "source_hashtags": orList(jx.List(item, "source_hashtags")), "topic": item["topic"], "source": item["source"],
		"source_key": ContentSourceKey(item), "board": item["board"], "thread_id": item["thread_id"], "post_id": item["post_id"],
		"source_url": SourcePostURL(item), "posted_at": item["posted_at"], "engagement": item["engagement"], "complaint_reason": complaintReason,
		"video": jx.Str(item, "video"), "video_via": jx.Str(item, "video_via"), "video_page": jx.Str(item, "video_page"), "image_local": jx.Str(item, "image_local"), "video_local": jx.Str(item, "video_local"),
		"phash": jx.Str(item, "phash"), "repeat_file_hashes": item["repeat_file_hashes"], "text_post": item["text_post"], "gallery": ContentGallery(item), "timestamp": now()}
	for _, k := range []string{"url", "article", "article_text", "article_source", "title", "source_sensitive", "nsfw", "safety", "interest", "practical_value", "specificity", "evidence", "analysis_model", "analysis_evidence", "media_incomplete", "text_incomplete", "video_unavailable", "video_error", "expected_video_count", "source_attachments", "attachment_inventory_incomplete", "attachment_recovered", "fetched_via"} {
		if v, ok := item[k]; ok {
			rec[k] = v
		}
	}
	if g := GeoClean(item["geo"]); g != nil {
		rec["geo"] = g
	}
	if jx.Has(item, "pooled_at") {
		rec["pooled_at"] = item["pooled_at"] // когда попал в пул: по нему студия строит «город»
	}
	for _, k := range []string{"description", "why_relevant", "topic", "source", "board", "thread_id", "post_id"} {
		if rec[k] == nil {
			rec[k] = ""
		}
	}
	if rec["posted_at"] == nil {
		rec["posted_at"] = 0
	}
	return rec
}

func orList(l []any) []any {
	if l == nil {
		return []any{}
	}
	return l
}

var dvachSourceRe = regexp.MustCompile(`(?i)Двач\s+/([a-z0-9_-]+)/`)

// SourcePostURL — ссылка на исходный пост: сохранённая (известные площадки по HTTPS) или собранная из полей Двача.
func SourcePostURL(item jx.M) string {
	// Prefer the post permalink over a channel URL when the parser has both.
	for _, link := range []string{jx.Str(item, "url"), jx.Str(item, "source_url")} {
		if link == "" {
			continue
		}
		if IsTrustedSourceURL(link) {
			return link
		}
		probe := jx.Copy(item)
		probe["source_url"] = link
		if RSSPostURLTrusted(probe) || federatedPostURLTrusted(probe) {
			return link
		}
	}
	board := jx.Str(item, "board")
	if board == "" {
		if m := dvachSourceRe.FindStringSubmatch(jx.Str(item, "source")); m != nil {
			board = m[1]
		}
	}
	thread, post := jx.Str(item, "thread_id"), jx.Str(item, "post_id")
	if IsValidDvachBoard(board) && IsValidDvachID(thread) && IsValidDvachID(post) {
		return DvachPostURL(board, thread, post)
	}
	return ""
}

// Fediverse post URLs can belong to different public instances. They are only
// exposed as HTTPS links, never fetched here; reject local or IP destinations.
func federatedPostURLTrusted(item jx.M) bool {
	key := jx.Str(item, "source_key")
	if !strings.HasPrefix(key, "mastodon:") && !strings.HasPrefix(key, "lemmy:") {
		return false
	}
	u, err := url.Parse(jx.Str(item, "source_url"))
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	h := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	return strings.Contains(h, ".") && net.ParseIP(h) == nil && !strings.HasSuffix(h, ".local") && !strings.HasSuffix(h, ".internal")
}

func PostItemHasVideo(item jx.M) bool {
	for _, f := range jx.Maps(item, "source_attachments") {
		if jx.Str(f, "kind") == "video" {
			return true
		}
	}
	if strings.TrimSpace(jx.Str(item, "video")) != "" ||
		(jx.Str(item, "video_via") != "" && jx.Str(item, "video_page") != "" && !jx.Bool(item, "video_unavailable")) {
		return true
	}
	return galleryHasMedia(item, true)
}

// Match ContentGallery's normalization without constructing new attachment maps.
// A single valid entry is not a separate gallery.
func galleryHasMedia(item jx.M, videoOnly bool) bool {
	count := 0
	hasVideo := false
	for _, f := range jx.Maps(item, "gallery") {
		img, video := jx.Str(f, "image"), jx.Str(f, "video")
		if img == "" && video == "" {
			continue
		}
		count++
		hasVideo = hasVideo || strings.TrimSpace(video) != ""
		if count > 1 && (!videoOnly || hasVideo) {
			return true
		}
	}
	return false
}

func PostItemHasMedia(item jx.M) bool {
	if len(jx.List(item, "source_attachments")) > 0 || jx.Bool(item, "attachment_inventory_incomplete") ||
		jx.Bool(item, "media_incomplete") || jx.Bool(item, "video_unavailable") ||
		jx.Int(item, "expected_video_count") > 0 || postHasStandaloneAudio(item) {
		return true
	}
	if strings.TrimSpace(jx.Str(item, "image")) != "" || strings.TrimSpace(jx.Str(item, "video")) != "" || jx.Str(item, "video_via") != "" ||
		jx.Str(item, "image_local") != "" || jx.Str(item, "video_local") != "" {
		return true
	}
	for _, s := range jx.Strs(item, "images") {
		if strings.TrimSpace(s) != "" {
			return true
		}
	}
	return galleryHasMedia(item, false)
}

var (
	textLinkRe    = regexp.MustCompile(`(?i)(?:https?://|t\.me/)\S+`)
	textHashRe    = regexp.MustCompile(`#[\p{L}\p{N}_]+`)
	textMentionRe = regexp.MustCompile(`@[\p{L}\p{N}_]+`)
	letterRe      = regexp.MustCompile(`\p{L}`)
)

// PostItemHasText — есть настоящий текст (хэштеги, ссылки, упоминания и эмодзи не считаются; меньше двух букв — нет).
func PostItemHasText(item jx.M) bool {
	caps := jx.List(item, "captions")
	cands := []string{jx.Str(item, "text")}
	if len(caps) > 0 {
		cands = append(cands, jx.ToStr(caps[0]))
	}
	for _, t := range cands {
		if t == "" || t == EmptyPostText {
			continue
		}
		t = textMentionRe.ReplaceAllString(textHashRe.ReplaceAllString(textLinkRe.ReplaceAllString(t, " "), " "), " ")
		if len(letterRe.FindAllStringIndex(t, 2)) >= 2 {
			return true
		}
	}
	return false
}

// ContentPassesMediaFilters — фильтры «Только с медиа» и «Только медиа».
func ContentPassesMediaFilters(item, filters jx.M) bool {
	if jx.Bool(filters, "media_only") || jx.Bool(filters, "media_no_text") {
		if !PostItemHasMedia(item) {
			return false
		}
	}
	return !jx.Bool(filters, "media_no_text") || !PostItemHasText(item)
}

// ContentForDisplay — запись для карточки: display_* — копия из кэша или исходная ссылка, preload — картинки следующих.
func (u *U) ContentForDisplay(item jx.M, upcoming []jx.M, remoteCheck bool) jx.M {
	itemKey := ContentItemKey(item)
	item = jx.Copy(item)
	// Video extraction needs the original Markdown attachment before display cleanup.
	rawText := jx.Str(item, "text")
	item["text"] = CleanPostDisplayText(rawText, item)
	if caps := jx.List(item, "captions"); len(caps) > 0 {
		cleaned := make([]any, len(caps))
		for i, c := range caps {
			cleaned[i] = CleanPostDisplayText(jx.ToStr(c), item)
		}
		item["captions"] = cleaned
	}
	// Older Lemmy records may have retained the video only in the Markdown body.
	if strings.HasPrefix(jx.Str(item, "source_key"), "lemmy:") && jx.Str(item, "video") == "" {
		if video := lemmyBodyVideo(rawText); video != "" {
			item["video"] = video
		}
	}
	main := ContentImageKey(item)
	// Both the normalized gallery and the main attachment are owned by this
	// request. Update their display fields without copying them again.
	display := func(f jx.M) jx.M {
		img := u.MediaExisting(jx.Str(f, "image_local"))
		if img == "" {
			img = jx.Str(f, "image")
		}
		f["display_image"] = img
		vid := ""
		if jx.Str(f, "video") != "" {
			if vid = u.MediaExisting(jx.Str(f, "video_local")); vid == "" {
				vid = jx.Str(f, "video")
			}
		}
		f["display_video"] = vid
		return f
	}
	own := jx.M{"image": main, "video": jx.Str(item, "video"), "image_local": jx.Str(item, "image_local"), "video_local": jx.Str(item, "video_local")}
	files := ContentGallery(item)
	gallery := make([]jx.M, 0, len(files)+1)
	mainIndex := galleryRecordMainIndex(files, item)
	for i, f := range files {
		if i == mainIndex {
			for _, field := range []string{"image_local", "video_local"} {
				if u.MediaExisting(jx.Str(own, field)) != "" {
					f[field] = own[field]
				}
			}
		}
		gallery = append(gallery, display(f))
	}
	shown := display(own)
	if len(gallery) > 0 && mainIndex < 0 {
		gallery = append(gallery, nil)
		copy(gallery[1:], gallery[:len(gallery)-1])
		gallery[0] = shown
	}
	caption := jx.Str(item, "text")
	if caps := jx.List(item, "captions"); len(caps) > 0 {
		caption = jx.ToStr(caps[0])
	}
	check := jx.M{"status": "ok", "problems": []any{}, "warnings": []any{}, "bad": []any{}}
	if PostItemHasVideo(item) || jx.Bool(item, "media_incomplete") || jx.Bool(item, "text_incomplete") || jx.Bool(item, "video_unavailable") || len(gallery) > 0 {
		check = u.TelegramPreflightItem(item, remoteCheck)
	}
	preload := make([]string, 0, len(upcoming))
	for _, it := range upcoming {
		p := u.MediaExisting(jx.Str(it, "image_local"))
		if p == "" {
			p = ContentImageKey(it)
		}
		if p != "" {
			preload = append(preload, p)
		}
	}
	qualityKey := ContentSourceKey(item)
	if jx.Str(item, "thread_id") != "" && (strings.HasPrefix(qualityKey, "dvach:") || strings.HasPrefix(qualityKey, "4chan:")) {
		qualityKey = SourceQualityKey(qualityKey) + ":" + jx.Str(item, "thread_id")
	}
	for k, v := range (jx.M{"item_key": itemKey, "images": []string{main}, "captions": []string{caption}, "source_url": SourcePostURL(item),
		"found_by": jx.Str(item, "found_by"), "gallery": gallery, "post_check": check, "display_image": shown["display_image"],
		"display_video": shown["display_video"], "source_quality": u.SourceQualityOf(u.Ctx, qualityKey, jx.Str(item, "topic")), "board_quality": u.BoardQualityOf(u.Ctx, qualityKey, jx.Str(item, "topic")), "tags_info": u.ContentTagsPublic(item["tags"]), "hashtags": u.PostHashtags(item), "preload": preload}) {
		item[k] = v
	}
	return item
}
