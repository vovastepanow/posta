package posta

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"posta/internal/config"
	"posta/internal/jx"
)

// Отобранные посты из истории; файлы достраиваются в фоне, пока ссылки источника живы.

const proposalsLimit = 100
const selectedPostMaxAge = 7 * 24 * 60 * 60

func (a *App) proposalMediaLost(r jx.M) bool {
	return jx.Bool(r, "media_gone") && a.MediaExisting(jx.Str(r, "image_local")) == "" && a.MediaExisting(jx.Str(r, "video_local")) == ""
}

// SavedProposalRecord is used by owner-scoped video polling and retries.
func (u *U) SavedProposalRecord(key string) jx.M {
	if key == "" {
		return nil
	}
	for _, item := range u.History()["liked"] {
		if ContentItemKey(item) == key && !jx.Bool(item, "proposal_hidden") && !jx.Bool(item, "content_deleted") &&
			!u.UARecordHidden(item) && (u.AdultAllowed() || !u.ContentIsAdult(item)) {
			return item
		}
	}
	return nil
}

// ProposalItems — записи «Предложки» текущей темы для показа, новые первыми.
func (u *U) ProposalItems(h History) []jx.M {
	items := []jx.M{}
	topic := u.SearchTopicKey()
	adult := u.AdultAllowed()
	for _, c := range []string{"liked"} {
		for _, r := range h[c] {
			if jx.Bool(r, "proposal_hidden") || u.UARecordHidden(r) || u.proposalMediaLost(r) || ContentItemKey(r) == "" || (!adult && u.ContentIsAdult(r)) {
				continue
			}
			if t := jx.Str(r, "topic"); t != "" && !u.TopicSame(t, topic) {
				continue
			}
			it := u.ContentForDisplay(r, nil, false)
			it["vote"] = c
			items = append(items, it)
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return jx.Int(items[i], "timestamp") > jx.Int(items[j], "timestamp") })
	if len(items) > proposalsLimit {
		items = items[:proposalsLimit]
	}
	return items
}

// pruneSelectedHistory оставляет в выбранной теме последние 100 видимых лайков.
// Данные оценки остаются, чтобы удаление содержимого не меняло качество источника и предпочтения.
func selectedPostExpired(r jx.M, at int64) bool {
	return !jx.Bool(r, "content_deleted") && jx.Int(r, "timestamp") < at-selectedPostMaxAge
}

func selectedPostCandidate(r jx.M, topic string, same func(string, string) bool) bool {
	t := jx.Str(r, "topic")
	return !jx.Bool(r, "proposal_hidden") && ContentItemKey(r) != "" && (t == "" || same(t, topic))
}

func selectedHistoryNeedsPrune(records []jx.M, topic string, same func(string, string) bool, at int64) bool {
	count := 0
	for _, r := range records {
		if selectedPostExpired(r, at) {
			return true
		}
		if selectedPostCandidate(r, topic, same) {
			count++
			if count > proposalsLimit {
				return true
			}
		}
	}
	return false
}

func pruneSelectedHistory(h History, topic string, same func(string, string) bool, at int64) []jx.M {
	var candidates []int
	var expired []int
	for i, r := range h["liked"] {
		if selectedPostExpired(r, at) {
			expired = append(expired, i)
			continue
		}
		if selectedPostCandidate(r, topic, same) {
			candidates = append(candidates, i)
		}
	}
	if len(candidates) > proposalsLimit {
		sort.SliceStable(candidates, func(i, j int) bool {
			return jx.Int(h["liked"][candidates[i]], "timestamp") > jx.Int(h["liked"][candidates[j]], "timestamp")
		})
		expired = append(expired, candidates[proposalsLimit:]...)
	}
	removed := make([]jx.M, 0, len(expired))
	for _, index := range expired {
		record := h["liked"][index]
		removed = append(removed, record)
		hash := sha1.Sum([]byte(ContentItemKey(record)))
		compact := jx.M{"image": "deleted:" + hex.EncodeToString(hash[:]), "proposal_hidden": true, "content_deleted": true}
		// Оставляем признаки оценки; ни сам пост, ни ссылки на его файлы не сохраняются.
		for _, key := range []string{"topic", "timestamp", "source", "source_key", "tags", "entity", "format", "description", "relevance", "rating_assigned", "complaint_reason"} {
			if value, ok := record[key]; ok {
				compact[key] = value
			}
		}
		h["liked"][index] = compact
	}
	return removed
}

// PruneSelectedPosts удаляет старое содержимое, сохраняя оценки. Общие файлы остаются, пока на них кто-то ссылается.
func (u *U) PruneSelectedPosts() error {
	topic, at := u.SearchTopicKey(), now()
	// Inspect only liked records on the common read-only path. The full
	// history transaction is needed only when there is something to compact.
	rows, err := u.DB.Pool.Query(u.Ctx, "SELECT data FROM history_items WHERE user_id = $1 AND collection = 'liked' ORDER BY position", u.ID)
	if err != nil {
		return err
	}
	records, err := decodeRows(rows)
	if err != nil {
		return err
	}
	if !selectedHistoryNeedsPrune(records, topic, u.TopicSame, at) {
		return nil
	}
	var removed []jx.M
	_, err = u.HistoryUpdate(func(h History) History {
		removed = pruneSelectedHistory(h, topic, u.TopicSame, at)
		if len(removed) == 0 {
			return nil
		}
		return h
	})
	if err != nil {
		return err
	}
	for _, record := range removed {
		for _, url := range MediaItemURLs(record) {
			u.MediaRemove(u.Ctx, url)
		}
	}
	return nil
}

// UpdateHistoryProposals — change(запись) → новая запись или nil (не менять). Возвращает число изменённых.
func (u *U) UpdateHistoryProposals(change func(r jx.M) jx.M) int {
	changed := 0
	u.HistoryUpdate(func(h History) History {
		for _, c := range config.ProposalCollections {
			for i, r := range h[c] {
				if n := change(r); n != nil {
					h[c][i] = n
					changed++
				}
			}
		}
		if changed == 0 {
			return nil
		}
		return h
	})
	return changed
}

func (u *U) ProposalHide(key string) error {
	if key == "" {
		return Bad("Не указана запись.")
	}
	found := false
	_, err := u.HistoryUpdate(func(h History) History {
		for i, r := range h["liked"] {
			if ContentItemKey(r) != key {
				continue
			}
			found = true
			if jx.Bool(r, "proposal_hidden") {
				return nil
			}
			h["liked"][i] = jx.Merge(r, jx.M{"proposal_hidden": true})
			return h
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !found {
		return NotFound("Запись не найдена.")
	}
	return nil
}

var proposalTmeRe = regexp.MustCompile(`^https://t\.me/([A-Za-z0-9_]{3,64})/(\d+)$`)

// proposalFetchMedia — медиа поста из источника: nil — источник недоступен, gone=true — пост удалён.
func (u *U) proposalFetchMedia(r jx.M) (m jx.M, gone bool) {
	image := ContentImageKey(r)
	if mm := proposalTmeRe.FindStringSubmatch(jx.Str(r, "source_url")); mm != nil {
		var id int64
		for _, ch := range mm[2] {
			id = id*10 + int64(ch-'0')
		}
		html := u.TelegramChannelPageCached(mm[1], id+1)
		if html == "" {
			return nil, false
		}
		for _, p := range TelegramPostsFromHTML(html, jx.M{"id": mm[1]}, 30, true, 0) {
			if jx.Str(p, "post_id") != mm[2] {
				continue
			}
			p = newAttachmentRecovery(u).post(p)
			if jx.Bool(p, "media_incomplete") || jx.Bool(p, "attachment_inventory_incomplete") || jx.Bool(p, "video_unavailable") || !proposalGalleryCompatible(r, p) {
				return nil, false
			}
			return p, false
		}
		// A missing post on a paginated public preview is not proof of deletion.
		return nil, false
	}
	if board, thread, post := jx.Str(r, "board"), jx.Str(r, "thread_id"), jx.Str(r, "post_id"); board != "" && thread != "" && post != "" {
		data := u.Fetch2chJSON(board, thread)
		if data == nil {
			return nil, false
		}
		for _, p := range DvachThreadPosts(data) {
			if jx.Str(p, "num") != post {
				continue
			}
			files := DvachPostMedia(board, p, true)
			video := ""
			for _, f := range files {
				if jx.Str(f, "image") == image {
					video = jx.Str(f, "video")
				}
			}
			gallery := []jx.M{}
			if len(files) > 1 {
				gallery = files
			}
			return jx.M{"video": video, "gallery": gallery}, false
		}
		return nil, true
	}
	return jx.M{"video": "", "gallery": []jx.M{}}, false
}

// A saved album must never shrink or change the type/order of its members
// because a later provider response is incomplete.
func proposalGalleryCompatible(old, fresh jx.M) bool {
	a, b := ContentGallery(old), ContentGallery(fresh)
	if len(a) > 1 {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if (jx.Str(a[i], "video") != "") != (jx.Str(b[i], "video") != "") {
				return false
			}
		}
	}
	x, y := jx.Maps(old, "source_attachments"), jx.Maps(fresh, "source_attachments")
	if len(x) > 0 && len(y) > 0 {
		if len(x) != len(y) {
			return false
		}
		for i := range x {
			if jx.Str(x[i], "kind") != jx.Str(y[i], "kind") {
				return false
			}
			if url := jx.Str(x[i], "url"); url != "" && jx.Str(y[i], "url") != "" && url != jx.Str(y[i], "url") {
				return false
			}
		}
	}
	if PostItemHasVideo(old) && !PostItemHasVideo(fresh) {
		return false
	}
	return true
}

func (a *App) galleryDownloadImage(url string) []byte {
	if url == "" {
		return nil
	}
	var b []byte
	if path := a.MediaPath(url); path != "" {
		b, _ = os.ReadFile(path)
	} else {
		b = a.HTTPMediaGet(url, 20*time.Second)
	}
	if len(b) == 0 || len(b) > config.MaxImageBytes {
		return nil
	}
	return b
}

// proposalCacheMedia — файлы поста в кэш, пока ссылки свежие.
func (u *U) proposalCacheMedia(r, m jx.M) jx.M {
	m = jx.Defaults(jx.Copy(m), jx.M{"video_local": "", "image_local": "", "image": ""})
	key := ContentImageKey(r)
	video := jx.Str(m, "video")
	if video == "" {
		video = jx.Str(r, "video")
	}
	if video != "" && u.MediaExisting(jx.Str(m, "video_local")) == "" && u.MediaExisting(jx.Str(r, "video_local")) == "" {
		if local := u.MediaExisting(video); local != "" {
			m["video_local"] = local
		} else if f := u.DownloadVideoTemp(video, config.VideoMaxBytes, nil); f != "" {
			m["video_local"] = u.CacheDownloadedVideo(video, f)
			os.Remove(f)
		}
	}
	if u.MediaExisting(jx.Str(m, "image_local")) == "" && u.MediaExisting(jx.Str(r, "image_local")) == "" {
		b := u.galleryDownloadImage(jx.Str(m, "image"))
		if b == nil {
			b = u.galleryDownloadImage(key)
		}
		if b != nil {
			m["image_local"] = u.MediaStoreImage(key, galleryPrepareImage(b))
		}
	}
	gallery := jx.Maps(m, "gallery")
	if len(gallery) == 0 {
		gallery = jx.Maps(r, "gallery")
	}
	if len(gallery) > 1 {
		old := ContentGallery(r)
		for i, f := range gallery {
			gallery[i] = jx.Copy(f)
			if i >= len(old) {
				continue
			}
			for _, field := range []string{"image", "video"} {
				if jx.Str(f, field) == jx.Str(old[i], field) && u.MediaExisting(jx.Str(f, field+"_local")) == "" {
					if local := u.MediaExisting(jx.Str(old[i], field+"_local")); local != "" {
						gallery[i][field+"_local"] = local
					}
				}
			}
		}
		m["gallery"] = u.GalleryCacheFiles(gallery, jx.Str(m, "image"))
	}
	return m
}

// A poster does not count as a cached video. Check every gallery member.
func (a *App) proposalCacheComplete(r jx.M) bool {
	if jx.Bool(r, "media_incomplete") || jx.Bool(r, "video_unavailable") {
		return false
	}
	files := ContentGallery(r)
	if len(files) == 0 {
		files = []jx.M{r}
	}
	for _, f := range files {
		field := "image"
		if jx.Str(f, "video") != "" {
			field = "video"
		}
		if a.MediaExisting(jx.Str(f, field+"_local")) == "" && a.MediaExisting(jx.Str(f, field)) == "" {
			return false
		}
	}
	return true
}

func proposalApply(r, m jx.M) jx.M {
	if len(ContentGallery(r)) > 1 && len(ContentGallery(m)) > 0 && !proposalGalleryCompatible(r, m) {
		return jx.Copy(r)
	}
	n := jx.Copy(r)
	pick := func(k string) {
		if v := m[k]; v != nil && jx.ToStr(v) != "" {
			n[k] = v
		}
	}
	pick("video")
	pick("video_local")
	pick("image_local")
	if g := jx.Maps(m, "gallery"); len(g) > 0 && len(g) >= len(ContentGallery(r)) {
		n["gallery"] = g
	}
	n["media_checked"], n["media_cached"] = true, jx.Bool(m, "media_cached")
	return n
}

// ProposalRefetch — загрузить медиа одной записи заново; gone — пост удалён у источника.
func (u *U) ProposalRefetch(image string) (jx.M, bool, error) {
	h := sha1.Sum([]byte(image))
	key := "proposal_refetch:" + u.ID + ":" + hex.EncodeToString(h[:])[:12]
	if now()-KV(u.App, u.Ctx, key, int64(0)) < 5 {
		return nil, false, &Error{429, "Эта запись уже загружается, подождите несколько секунд."}
	}
	u.KVSet(u.Ctx, key, now(), time.Minute)
	var record jx.M
	hist := u.History()
	for _, c := range config.ProposalCollections {
		for _, r := range hist[c] {
			if record == nil && ContentItemKey(r) == image {
				record = r
			}
		}
	}
	if record == nil || jx.Bool(record, "proposal_hidden") || jx.Bool(record, "content_deleted") {
		return nil, false, NotFound("Запись не найдена.")
	}
	if via, page := jx.Str(record, "video_via"), jx.Str(record, "video_page"); (via == "ytdlp" || via == "tgu") && page != "" && VideoPageVia(page) == via {
		if via == "tgu" && !u.TelegramUserConnected() {
			return nil, false, &Error{409, "Подключите личный аккаунт Telegram для скачивания видео."}
		}
		if u.MediaExisting(jx.Str(record, "video_local")) != "" {
			return u.ContentForDisplay(record, nil, false), false, nil
		}
		var updated jx.M
		if _, err := u.HistoryUpdate(func(h History) History {
			for i, item := range h["liked"] {
				if ContentItemKey(item) == image && !jx.Bool(item, "proposal_hidden") && !jx.Bool(item, "content_deleted") {
					updated = jx.Merge(item, jx.M{"video": "", "video_local": "", "video_unavailable": false, "video_error": "", "media_gone": false})
					h["liked"][i] = updated
					return h
				}
			}
			return nil
		}); err != nil {
			return nil, false, err
		}
		if updated == nil {
			return nil, false, NotFound("Запись не найдена.")
		}
		u.VideoEnqueue(u.Ctx, u.ID, ContentItemKey(updated), page, via, true)
		return u.ContentForDisplay(updated, nil, false), false, nil
	}
	m, gone := u.proposalFetchMedia(record)
	if m == nil && !gone {
		m, gone = u.proposalFetchMedia(record) // источник мог моргнуть: одна повторная попытка
	}
	if gone {
		u.UpdateHistoryProposals(func(r jx.M) jx.M {
			if ContentItemKey(r) != image {
				return nil
			}
			n := jx.Copy(r)
			n["media_gone"] = true
			return n
		})
		return nil, true, nil
	}
	if m == nil {
		return nil, false, &Error{503, "Источник не отвечает, попробуйте позже."}
	}
	m = u.proposalCacheMedia(record, m)
	m["media_cached"] = u.proposalCacheComplete(proposalApply(record, m))
	if jx.Str(m, "image_local") == "" && jx.Str(m, "video_local") == "" && u.MediaExisting(jx.Str(record, "image_local")) == "" && u.MediaExisting(jx.Str(record, "video_local")) == "" {
		return nil, false, &Error{502, "Не удалось скачать файл: источник не отдал его."}
	}
	u.UpdateHistoryProposals(func(r jx.M) jx.M {
		if ContentItemKey(r) != image {
			return nil
		}
		return proposalApply(r, m)
	})
	return u.ContentForDisplay(proposalApply(record, m), nil, true), false, nil
}

func (u *U) proposalPending() []jx.M {
	var out []jx.M
	h := u.History()
	for _, c := range config.ProposalCollections {
		for _, r := range h[c] {
			// Pending worker-managed videos are handled by the video queue,
			// not by repeated attempts to fetch a poster from the source.
			if jx.Str(r, "video_via") != "" && jx.Str(r, "video") == "" {
				continue
			}
			if PostItemHasMedia(r) && !jx.Bool(r, "media_cached") && !jx.Bool(r, "proposal_hidden") && !jx.Bool(r, "media_gone") {
				out = append(out, r)
			}
		}
	}
	return out
}

func (u *U) ProposalProgress() jx.M { return KV(u.App, u.Ctx, "proposal_progress:"+u.ID, jx.M{}) }

func (u *U) proposalProgressWrite(p jx.M) { u.KVSet(u.Ctx, "proposal_progress:"+u.ID, p, 24*time.Hour) }

var backfillRuns sync.Map // uid → struct{}

// ProposalBackfillAsync — несверенные записи достраиваются в фоне. true — идёт.
func (u *U) ProposalBackfillAsync() bool {
	if _, running := backfillRuns.Load(u.ID); running {
		return true
	}
	pending := u.proposalPending()
	if len(pending) == 0 && now()-u.CheckedAt("proposals") < config.PoolLivenessInterval {
		return false
	}
	if _, loaded := backfillRuns.LoadOrStore(u.ID, struct{}{}); loaded {
		return true
	}
	u.proposalProgressWrite(jx.M{"total": len(pending), "done": 0, "running": true, "updated_at": now()})
	uid := u.ID
	u.Go("backfill", func(ctx context.Context) {
		defer backfillRuns.Delete(uid)
		w := u.User(ctx, uid, nil)
		w.ProposalPruneDeadThreads(false)
		for i := 0; i < 50 && ctx.Err() == nil; i++ {
			if w.ProposalBackfillMedia(6) == 0 {
				break
			}
		}
		p := w.ProposalProgress()
		p["running"], p["updated_at"] = false, now()
		w.proposalProgressWrite(p)
	})
	return true
}

func (u *U) ProposalRefreshing() bool {
	_, running := backfillRuns.Load(u.ID)
	return running
}

// ProposalBackfillMedia — до limit записей сверяются с источником и кэшируются. Возвращает число обновлённых.
func (u *U) ProposalBackfillMedia(limit int) int {
	todo := map[string]jx.M{}
	var order []string
	for _, r := range u.proposalPending() {
		if len(order) < limit {
			k := ContentItemKey(r)
			if _, ok := todo[k]; !ok {
				todo[k] = r
				order = append(order, k)
			}
		}
	}
	if len(order) == 0 {
		return 0
	}
	found, gone := map[string]jx.M{}, map[string]bool{}
	for _, k := range order {
		r := todo[k]
		m, g := u.proposalFetchMedia(r)
		switch {
		case g:
			gone[k] = true
		case m != nil:
			c := u.proposalCacheMedia(r, m)
			c["media_cached"] = u.proposalCacheComplete(proposalApply(r, c))
			if jx.Bool(c, "media_cached") || jx.Str(c, "image_local") != "" || jx.Str(c, "video_local") != "" || len(jx.Maps(c, "gallery")) > 1 {
				found[k] = c
			}
		}
		p := u.ProposalProgress()
		p["done"], p["updated_at"] = jx.Int(p, "done")+1, now()
		u.proposalProgressWrite(p)
	}
	if len(found) == 0 && len(gone) == 0 {
		// источник недоступен: помечаем проверенными, чтобы не крутиться по кругу
		return 0
	}
	return u.UpdateHistoryProposals(func(r jx.M) jx.M {
		k := ContentItemKey(r)
		if m, ok := found[k]; ok && !jx.Bool(r, "media_cached") {
			next := proposalApply(r, m)
			if jx.Equal(r, next) {
				return nil
			}
			return next
		}
		if gone[k] && !jx.Bool(r, "media_gone") {
			n := jx.Copy(r)
			n["media_gone"] = true
			return n
		}
		return nil
	})
}

// dvachThreadsLiveness — ключ треда → false (удалён) | номера живых постов | nil (неизвестно).
func (a *App) dvachThreadsLiveness(threads map[string][2]string) map[string]any {
	states := map[string]any{}
	for key, t := range threads {
		state, posts := a.DvachThreadState(t[0], t[1])
		switch state {
		case "gone":
			states[key] = false
		case "alive":
			nums := map[string]bool{}
			for _, p := range posts {
				nums[jx.Str(p, "num")] = true
			}
			states[key] = nums
		default:
			states[key] = nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return states
}

func dvachItemGone(item jx.M, states map[string]any) bool {
	switch s := states[jx.Str(item, "board")+"/"+jx.Str(item, "thread_id")].(type) {
	case bool:
		return !s
	case map[string]bool:
		return jx.Str(item, "post_id") != "" && !s[jx.Str(item, "post_id")]
	}
	return false
}

// ProposalPruneDeadThreads — прячет посты мёртвых тредов без своей копии картинки.
func (u *U) ProposalPruneDeadThreads(force bool) int {
	if !force && now()-u.CheckedAt("proposals") < config.PoolLivenessInterval {
		return 0
	}
	threads := map[string][2]string{}
	h := u.History()
	for _, c := range config.ProposalCollections {
		for _, r := range h[c] {
			if !jx.Bool(r, "proposal_hidden") && jx.Str(r, "board") != "" && jx.Str(r, "thread_id") != "" && len(threads) < config.PoolLivenessMaxThreads {
				threads[jx.Str(r, "board")+"/"+jx.Str(r, "thread_id")] = [2]string{jx.Str(r, "board"), jx.Str(r, "thread_id")}
			}
		}
	}
	states := u.dvachThreadsLiveness(threads)
	hidden := u.UpdateHistoryProposals(func(r jx.M) jx.M {
		if jx.Bool(r, "proposal_hidden") || !dvachItemGone(r, states) || u.MediaExisting(jx.Str(r, "image_local")) != "" {
			return nil
		}
		n := jx.Copy(r)
		n["proposal_hidden"], n["proposal_dead"] = true, true
		return n
	})
	u.MarkChecked("proposals")
	return hidden
}

var oldMediaRe = regexp.MustCompile(`^media_cache/([a-f0-9]{32}\.[a-z0-9]{2,5})$`)

// mediaRepairRecord — ссылки на пропавшие файлы очищаются; запись «Предложки» с источником помечается на повторную загрузку.
func (a *App) mediaRepairRecord(r jx.M, redownload bool, stats map[string]int) jx.M {
	changed := false
	fix := func(e jx.M) jx.M {
		e = jx.Copy(e)
		for _, f := range []string{"image_local", "video_local"} {
			url := jx.Str(e, f)
			if url == "" {
				continue
			}
			if m := oldMediaRe.FindStringSubmatch(url); m != nil && fileExists(a.Cfg.MediaDir+"/"+m[1]) {
				e[f] = strings.TrimRight(a.Cfg.MediaURL, "/") + "/" + m[1]
				stats["fixed"]++
				changed = true
			} else if a.MediaExisting(url) == "" {
				e[f] = ""
				stats["cleared"]++
				changed = true
			}
		}
		return e
	}
	before := stats["cleared"]
	n := fix(r)
	if g := jx.Maps(r, "gallery"); len(g) > 0 {
		var ng []jx.M
		for _, x := range g {
			ng = append(ng, fix(x))
		}
		n["gallery"] = ng
	}
	hasSource := strings.HasPrefix(jx.Str(r, "source_url"), "https://t.me/") || (jx.Str(r, "board") != "" && jx.Str(r, "thread_id") != "" && jx.Str(r, "post_id") != "")
	if redownload && stats["cleared"] > before && hasSource && !jx.Bool(r, "media_gone") {
		delete(n, "media_cached")
		delete(n, "media_checked")
		stats["marked"]++
	}
	if !changed {
		return nil
	}
	return n
}

// MediaRepairUser — ремонт ссылок на кэш в пуле и истории.
func (u *U) MediaRepairUser(dryRun bool) map[string]int {
	stats := map[string]int{"fixed": 0, "cleared": 0, "marked": 0}
	u.PoolUpdate(func(pool []jx.M) []jx.M {
		changed := false
		for i, r := range pool {
			if n := u.mediaRepairRecord(r, false, stats); n != nil {
				pool[i], changed = n, true
			}
		}
		if !changed || dryRun {
			return nil
		}
		return pool
	})
	u.HistoryUpdate(func(h History) History {
		changed := false
		for _, c := range config.HistoryCollections {
			for i, r := range h[c] {
				if n := u.mediaRepairRecord(r, contains(config.ProposalCollections, c), stats); n != nil {
					h[c][i], changed = n, true
				}
			}
		}
		if !changed || dryRun {
			return nil
		}
		return h
	})
	return stats
}
