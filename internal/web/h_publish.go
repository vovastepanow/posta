package web

import (
	"encoding/json"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"posta/internal/config"
	"posta/internal/jx"
	"posta/internal/posta"
)

// ---- Публикация ----

func checkPublishTime(c *Ctx, at int64) error {
	if at < now()+int64(c.A.TInt("min_delay")) {
		return fail(400, "Отложенный пост нужно назначить минимум на минуту вперёд.")
	}
	if at > now()+config.TelegramMaxDelayDays*86400 {
		return fail(400, "Отложить пост можно не больше чем на "+strconv.Itoa(config.TelegramMaxDelayDays)+" дней.")
	}
	return nil
}

func publish(c *Ctx) (any, error) {
	u := c.U
	fields := c.In
	var uploads map[string]string
	if strings.HasPrefix(c.R.Header.Get("Content-Type"), "multipart/") {
		if err := parseUploadForm(c, publishRequestMaxBytes, 32<<20); err != nil {
			return nil, err
		}
		defer c.R.MultipartForm.RemoveAll()
		fields = jx.M{}
		for key, values := range c.R.MultipartForm.Value {
			if len(values) > 0 {
				fields[key] = values[0]
			}
		}
		dir, err := os.MkdirTemp("", "posta-pub-")
		if err != nil {
			return nil, fail(500, "Не удалось создать каталог загрузки.")
		}
		defer os.RemoveAll(dir)
		uploads, err = publishUploadPaths(c.R.MultipartForm, dir)
		if err != nil {
			return nil, err
		}
	}
	ch, err := u.PublishChannelResolve(jx.Str(fields, "channel"))
	if err != nil {
		return nil, err
	}
	if ch.Platform != "" && !posta.PublishingInScope(ch.Platform) {
		return nil, fail(422, "Публикация на этой площадке отключена.")
	}
	text := posta.PostCaptionClean(jx.Str(fields, "text"))
	var rawItems []jx.M
	if s, isStr := fields["media"].(string); isStr && s != "" {
		if json.Unmarshal([]byte(s), &rawItems) != nil {
			return nil, fail(400, "Некорректный список медиа.")
		}
	} else {
		rawItems = jx.Maps(fields, "media")
	}
	if len(rawItems) > config.TelegramMaxMedia {
		return nil,fail(400,"В пост помещается не больше 10 файлов.")
	}
	if d := u.PublishMediaDenied(rawItems); d != "" {
		return nil, fail(422, d)
	}
	var items []posta.MediaItem
	var kinds []string
	for _, it := range rawItems {
		up := ""
		if v, has := it["upload"]; has && v != nil {
			up = jx.ToStr(v)
		}
		items = append(items, posta.MediaItem{Kind: jx.Str(it, "kind"), Src: jx.Str(it, "src"), Name: jx.Str(it, "name"), Upload: up, CoverUpload:jx.ToStr(it["cover_upload"])})
		kinds = append(kinds, jx.Str(it, "kind"))
	}
	at := jx.Int(fields, "scheduled_ts")
	mode := jx.Str(fields, "mode")
	if mode == "" {
		mode = "now"
		if at != 0 {
			mode = "native"
		}
	}
	if !contains([]string{"now", "native", "queue", "slot"}, mode) {
		return nil, fail(400, "Неизвестный режим публикации.")
	}
	var poll jx.M
	switch p := fields["poll"].(type) {
	case string:
		if p != "" {
			if poll = jx.Unmarshal([]byte(p)); poll == nil {
				return nil, fail(400, "Некорректный опрос.")
			}
		}
	case map[string]any:
		poll = p
	}
	var record jx.M
	switch r := fields["record"].(type) {
	case string:
		record = jx.Unmarshal([]byte(r))
	case map[string]any:
		record = r
	}
	recordKey := ""
	var sourceMeta jx.M
	if record != nil {
		recordKey = jx.Str(record, "item_key")
		if recordKey == "" {
			recordKey = posta.ContentItemKey(record)
		}
		source := posta.SourceQualityKey(jx.Str(record, "source_key"))
		if source != "" && len(source) <= 600 {
			topic := jx.Str(record, "topic")
			if topic == "" {
				topic = c.U.CurrentTopic()
			}
			if len(topic) <= 300 {
				sourceMeta = jx.M{"source_key": source, "topic": topic}
			}
		}
	}
	if poll != nil && mode == "native" {
		return nil, fail(422, "Опросы ставятся в очередь Posta или публикуются сразу: через «Отложенные» Telegram опросы пока не ставятся.")
	}
	platform := ch.Platform
	if poll!=nil{
		poll,err=u.ChannelPollCheck(ch,poll);if err!=nil{return nil,fail(422,err.Error())}
		text,err=posta.PollContentText(platform,text,len(items),poll);if err!=nil{return nil,fail(422,err.Error())}
	}
	var rawExtras jx.M
	switch e:=fields["extras"].(type){
	case string:if e!=""{rawExtras=jx.Unmarshal([]byte(e));if rawExtras==nil{return nil,fail(400,"Некорректные дополнения поста.")}}
	case map[string]any:rawExtras=e
	}
	extras,err:=posta.PublishExtrasForChannel(ch,text,kinds,poll,rawExtras)
	if err!=nil{return nil,fail(422,err.Error())}
	if mode=="native"&&len(extras)>0{return nil,fail(422,"Эти дополнения доступны через очередь Posta.")}
	if platform != "telegram" {
		n, _ := c.A.NetworkFor(platform)
		title := platform
		if n != nil {
			title = n.Title
		}
		if mode == "native" {
			return nil, fail(422, title+": отложка средствами соцсети пока только в Telegram.")
		}
		if !posta.PostExtrasStandalone(extras){if err := c.A.NetworkDeliveryPreflight(platform, posta.PollPreflightText(text,poll), kinds); err != nil {
			return nil, fail(422, err.Error())
		}}
	}
	if mode == "now" {
		at = 0
	}
	if (mode == "native" || mode == "queue") && at == 0 {
		return nil, fail(400, "Укажите время публикации.")
	}
	var slotAt *int64
	if mode == "slot" {
		if len(jx.Map(posta.ChannelSchedule(ch), "slots")) == 0 {
			return nil, fail(422, "У канала не настроено расписание: «Соцсети» → канал → «Расписание».")
		}
		s := c.A.ChannelNextSlot(ch, now(), u.Outbox())
		if s == nil {
			return nil, fail(422, "В расписании канала нет свободного слота в ближайшие 60 дней.")
		}
		at = jx.Int(s, "publish_at")
		sa := jx.Int(s, "slot_at")
		slotAt = &sa
	}
	if at != 0 {
		if err := checkPublishTime(c, at); err != nil {
			return nil, err
		}
	}
	if mode == "native" && !u.TelegramUserConnected() {
		return nil, fail(422, "Отложенные посты ставятся средствами Telegram: подключите свой аккаунт в «Личном кабинете» → «Соцсети» → Telegram. Без отложки пост можно опубликовать сразу. Или выберите «Через очередь Posta».")
	}
	if d := u.BillingPostDenied(at != 0); d != "" {
		return nil, fail(429, d)
	}
	// дальше — долгая работа: обрыв соединения браузером её не прерывает
	w, cancel := c.userDetached(15 * time.Minute)
	defer cancel()
	progressID := jx.Str(fields, "progress_id")
	progress := func(stage string, p *float64) { posta.PublishProgressSet(progressID, stage, p) }
	work, err := posta.TelegramWorkDir()
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	var response jx.M
	if poll == nil || jx.Bool(poll,"with_content") {
		limit := config.TelegramTextLimit
		if len(items) > 0 {
			limit = config.TelegramCaptionLimit
		}
		if platform != "telegram" {
			if n, _ := c.A.NetworkFor(platform); n != nil {
				limit = posta.NetworkTextLimit(n, len(items) > 0)
			}
		}
		if !posta.PostExtrasStandalone(extras)&&!jx.Bool(extras,"ig_story")&&!contains(kinds,"sticker")&&!contains(kinds,"video_note"){text = posta.TextWithHashtags(text, w.ChannelHashtags(ch, posta.PublishHashtagsInput(fields["hashtags"])), limit)}
		if platform == "telegram" && !posta.PostExtrasStandalone(extras) {
			if err := posta.TelegramMediaTextCheck(text, kinds); err != nil {
				return nil, err
			}
		}
	}
	route := "bot"
	if mode == "native" {
		route = "account"
	}
	prepared, err := w.DeliveryPrepareMedia(platform,items, uploads, work, route, progress,extras)
	if err != nil {
		return nil, fail(422, err.Error())
	}
	switch mode {
	case "queue", "slot":
		r, err := w.OutboxQueuePost(ch, text, prepared, at, slotAt, work, poll, posta.PublishArticleInput(fields["article"]), "", recordKey, sourceMeta,extras)
		if err != nil {
			return nil, fail(422, err.Error())
		}
		response = r
		w.KickPublisher()
	case "native":
		ids, err := w.TelegramUserSchedule(ch, text, prepared, at, progress)
		if err != nil {
			return nil, fail(422, err.Error())
		}
		id, trackingErr := w.TelegramRecordNativePost(text, prepared, at, ids, ch.ID, recordKey, sourceMeta)
		response = jx.M{"scheduled": true, "id": id, "publish_at": at, "native": true}
		if trackingErr != nil {
			w.Log("Telegram принял отложенную публикацию, но локальная запись не сохранена: %v", trackingErr)
			response["warning"] = "Telegram принял пост, но Posta не смогла сохранить его в календаре. Проверьте «Отложенные» в Telegram; повторно отправлять пост не нужно."
		}
	default:
		post := jx.M{"text": text, "media": posta.PreparedMaps(prepared),"extras":extras}
		if poll != nil {
			post["poll"] = poll
		}
		var sent *posta.SentResult
		if platform == "telegram" && poll == nil {
			sent, err = w.TelegramPublishPrepared(w.Ctx, ch, text, prepared, progress,extras)
		} else {
			sent, err = w.OutboxSendPost(w.Ctx, w.ID, post, ch)
		}
		if err != nil {
			return nil, fail(422, err.Error())
		}
		shown := sent.MediaKept
		if shown == nil {
			shown = prepared
		}
		kind, dur := "", 0
		if len(shown) > 0 {
			kind, dur = shown[0].Kind, shown[0].Duration
		}
		skipped := sent.Skipped
		w.TelegramLogPublished(jx.Merge(posta.TelegramPostSummary(posta.PostExtrasSummary(posta.PollPreflightText(text,poll),extras), len(shown)), jx.M{"at": now(), "scheduled_for": 0, "url": sent.URL, "status": "ok", "error": "", "warning":sent.Warning,"comment_id":sent.CommentID,
			"media_src": posta.MediaSourcesOf(posta.PreparedMaps(shown)), "channel": ch.ID, "channel_title": ch.ChatTitle, "kind": kind, "duration": dur,
			"thumb_id": w.PostThumbMake(posta.PreparedMaps(shown)), "skipped": orStrs(skipped), "source_key": jx.Str(sourceMeta, "source_key"), "topic": jx.Str(sourceMeta, "topic"), "record": recordKey}))
		response = jx.M{"scheduled": false, "url": sent.URL, "messages": len(sent.MessageIDs)+len(sent.ExternalIDs), "skipped": orStrs(skipped),"warning":sent.Warning,"comment_id":sent.CommentID}
	}
	w.BillingPostUsed()
	if recordKey != "" {
		response["marked"] = nilIfEmpty(w.ContentMarkPosted(recordKey))
	}
	return ok(response), nil
}

func orStrs(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func telegramRetry(c *Ctx) (any, error) {
	id := c.Str("id")
	if !postIDRe.MatchString(id) {
		return nil, fail(400, "Некорректный номер поста.")
	}
	found := false
	_, err := c.U.OutboxUpdate(func(q []jx.M) []jx.M {
		for _, e := range q {
			if jx.Str(e, "id") == id && jx.Str(e, "status") == "failed" {
				found = true
				e["status"], e["attempts"], e["error"], e["next_try_at"] = "queued", 0, "", 0
				e["publish_at"] = max(jx.Int(e, "publish_at"), now()+60)
			}
		}
		return q
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fail(404, "Этого поста нет среди неудачных.")
	}
	c.U.KickPublisher()
	return ok(nil), nil
}

func telegramReschedule(c *Ctx) (any, error) {
	u := c.U
	id := c.Str("id")
	if !postIDRe.MatchString(id) {
		return nil, fail(400, "Некорректный номер поста.")
	}
	queue := u.Outbox()
	var post jx.M
	for _, e := range queue {
		if jx.Str(e, "id") == id {
			post = e
		}
	}
	if post == nil {
		return nil, fail(404, "Такого поста нет.")
	}
	if jx.Str(post, "status") != "queued" {
		return nil, fail(409, "Перенести можно только пост, который ждёт публикации.")
	}
	group := jx.Str(post, "group")
	var members []jx.M
	for _, e := range queue {
		if (group != "" && jx.Str(e, "group") == group && jx.Str(e, "status") == "queued") || (group == "" && jx.Str(e, "id") == id) {
			members = append(members, e)
		}
	}
	type move struct {
		at   int64
		slot *int64
	}
	plan := map[string]move{}
	if jx.Bool(c.In, "slot") {
		for _, m := range members {
			ch := u.TelegramConnection(jx.Str(m, "channel"))
			if ch == nil {
				ch = u.Channel(jx.Str(m, "channel"))
			}
			if ch == nil {
				return nil, fail(404, "Канал не найден: обновите страницу.")
			}
			s := c.A.ChannelNextSlot(ch, now(), u.Outbox())
			if s == nil {
				return nil, fail(422, "В расписании канала нет свободного слота в ближайшие 60 дней.")
			}
			sa := jx.Int(s, "slot_at")
			plan[jx.Str(m, "id")] = move{jx.Int(s, "publish_at"), &sa}
		}
	} else {
		at := jx.Int(c.In, "publish_at")
		if err := checkPublishTime(c, at); err != nil {
			return nil, err
		}
		for _, m := range members {
			plan[jx.Str(m, "id")] = move{at, nil}
		}
	}
	if d := u.BillingPostDenied(true); d != "" {
		return nil, fail(429, d)
	}
	moved := 0
	_, err := u.OutboxUpdate(func(q []jx.M) []jx.M {
		for _, e := range q {
			if _, has := plan[jx.Str(e, "id")]; has && jx.Str(e, "status") == "queued" {
				moved++
			}
		}
		if moved != len(plan) {
			return nil
		}
		for _, e := range q {
			if m, has := plan[jx.Str(e, "id")]; has && jx.Str(e, "status") == "queued" {
				e["publish_at"], e["slot"] = m.at, m.slot != nil
				if m.slot != nil {
					e["slot_at"] = *m.slot
				} else {
					e["slot_at"] = nil
				}
			}
		}
		return q
	})
	if err != nil {
		return nil, err
	}
	if moved != len(plan) {
		return nil, fail(409, "Очередь изменилась: обновите календарь и повторите перенос.")
	}
	return ok(jx.M{"publish_at": plan[id].at, "slot": plan[id].slot != nil, "moved": moved}), nil
}

// Keep all publication destinations in one owner-scoped snapshot. Legacy
// posts without a channel ID use the first Telegram channel.
type publicationChannels struct {
	telegram []*posta.Channel
	byID     map[string]*posta.Channel
}

func newPublicationChannels(channels []*posta.Channel) publicationChannels {
	out := publicationChannels{byID: make(map[string]*posta.Channel, len(channels))}
	for _, ch := range channels {
		if ch == nil {
			continue
		}
		out.byID[ch.ID] = ch
		if ch.Platform == "telegram" {
			out.telegram = append(out.telegram, ch)
		}
	}
	return out
}

func (s publicationChannels) connected() bool {
	return len(s.telegram) > 0 && s.telegram[0].Token != ""
}

func (s publicationChannels) fields(id string) jx.M {
	ch := s.byID[id]
	if id == "" && len(s.telegram) > 0 {
		ch = s.telegram[0]
	}
	if ch == nil {
		return jx.M{"channel": "", "channel_title": ""}
	}
	return jx.M{"channel": ch.ID, "channel_title": ch.ChatTitle}
}

func publicationSummaryText(e jx.M) string {
	return posta.PostExtrasSummary(posta.PollPreflightText(jx.Str(e, "text"), jx.Map(e, "poll")), jx.Map(e, "extras"))
}

func telegramQueue(c *Ctx) (any, error) {
	u := c.U
	resources := newPublicationChannels(u.Channels())
	channels := resources.telegram
	connected := resources.connected()
	if c.Q("summary") == "1" {
		return jx.M{"connected": connected, "native_account": u.TelegramUserConnected(), "channels": telegramChannelsPublic(c, channels)}, nil
	}
	u.TelegramSettleNativePosts()
	scheduled := []jx.M{}
	for _, e := range u.Outbox() {
		scheduled = append(scheduled, jx.Merge(jx.Merge(posta.TelegramPostSummary(publicationSummaryText(e), len(jx.List(e, "media"))), resources.fields(jx.Str(e, "channel"))),
			jx.M{"id": e["id"], "publish_at": jx.Int(e, "publish_at"), "status": e["status"], "attempts": jx.Int(e, "attempts"), "error": jx.Str(e, "error")}))
	}
	sort.SliceStable(scheduled, func(i, j int) bool { return jx.Int(scheduled[i], "publish_at") < jx.Int(scheduled[j], "publish_at") })
	var channel any
	if connected {
		channel = jx.M{"title": channels[0].ChatTitle, "username": channels[0].ChatUsername}
	}
	return jx.M{"connected": connected, "native_account": u.TelegramUserConnected(), "channel": channel, "channels": telegramChannelsPublic(c, channels), "scheduled": scheduled,
		"published": orMaps(u.Published(10))}, nil
}

func orMaps(l []jx.M) []jx.M {
	if l == nil {
		return []jx.M{}
	}
	return l
}

func thumbFields(e jx.M) jx.M {
	if id := jx.Str(e, "thumb_id"); id != "" {
		return jx.M{"thumb": true, "thumb_url": "index.php?" + url.Values{"action": {"post_thumb"}, "id": {id}}.Encode()}
	}
	media := jx.Maps(e, "media")
	if jx.Str(e, "status") != "telegram" && jx.Str(e, "id") != "" && len(media) > 0 && jx.Str(media[0], "kind") == "photo" {
		return jx.M{"thumb": true, "thumb_url": "index.php?" + url.Values{"action": {"outbox_media"}, "id": {jx.Str(e, "id")}}.Encode()}
	}
	return jx.M{"thumb": false, "thumb_url": ""}
}

func calendar(c *Ctx) (any, error) {
	u := c.U
	u.TelegramSettleNativePosts()
	resources := newPublicationChannels(u.Channels())
	published := u.CalendarPublishedRecent()
	hashes := map[string]string{}
	var channels []jx.M
	byID := map[string]jx.M{}
	chans := resources.telegram
	for i, ch := range telegramChannelsPublic(c, chans) {
		ch["reach"] = c.A.ChannelReachCached(chans[i])
		channels = append(channels, ch)
		byID[jx.Str(ch, "id")] = ch
	}
	posts := []jx.M{}
	for _, e := range u.Outbox() {
		media := jx.Maps(e, "media")
		kind, dur, src := "", int64(0), ""
		if len(media) > 0 {
			kind, dur, src = jx.Str(media[0], "kind"), jx.Int(media[0], "duration"), jx.Str(media[0], "src")
		}
		var forecast any
		if ch := byID[jx.Str(e, "channel")]; ch != nil {
			if r, isReach := ch["reach"].(*posta.Reach); isReach {
				if f := posta.ChannelForecast(r, jx.Int(e, "publish_at"), jx.Str(jx.Map(ch, "schedule"), "tz")); f != nil {
					forecast = *f
				}
			}
		}
		text := publicationSummaryText(e)
		p := jx.Merge(jx.Merge(posta.TelegramPostSummary(text, len(media)), resources.fields(jx.Str(e, "channel"))), jx.M{"id": e["id"],
			"status": e["status"], "error": jx.Str(e, "error"), "full_text": trimRunes(strings.TrimSpace(text), 600), "article": e["article"],
			"group": jx.Str(e, "group"), "kind": kind, "duration": dur, "poll": jx.Has(e, "poll") && e["poll"] != nil, "at": jx.Int(e, "publish_at"), "forecast": forecast,
			"item_key": jx.Str(e, "record"), "image_key": src, "duplicate": c.A.CalendarDuplicateOf(jx.M{"image": src, "text": jx.Str(e, "text")}, jx.Str(e, "channel"), published, hashes)})
		posts = append(posts, jx.Merge(p, thumbFields(e)))
	}
	sent := u.Published(200)
	var sentPosts []jx.M
	for _, e := range sent {
		at := jx.Int(e, "scheduled_for")
		if at == 0 {
			at = jx.Int(e, "at")
		}
		status := "sent"
		if s := jx.Str(e, "status"); s != "" && s != "ok" {
			status = "failed"
		}
		sentPosts = append(sentPosts, jx.Merge(jx.Merge(posta.TelegramPostSummary(jx.Str(e, "text"), int(jx.Int(e, "media"))), jx.M{"id": "", "at": at, "status": status,
			"error": jx.Str(e, "error"), "warning":jx.Str(e,"warning"),"comment_id":jx.Str(e,"comment_id"), "url": jx.Str(e, "url"), "channel": jx.Str(e, "channel"), "channel_title": jx.Str(e, "channel_title"), "full_text": jx.Str(e, "text"),
			"kind": jx.Str(e, "kind"), "duration": jx.Int(e, "duration"), "poll": false}), thumbFields(e)))
	}
	pending := false
	external := c.A.CalendarExternalPosts(chans, u.Published(500), &pending)
	all := append(append(external, sentPosts...), posts...)
	var hint any
	if h := jx.Map(u.Settings(), "hints"); h != nil {
		hint = h["calendar_v3"]
	}
	if channels == nil {
		channels = []jx.M{}
	}
	return jx.M{"connected": resources.connected(), "now": now(), "channels": channels, "posts": orMaps(all), "history_pending": pending, "hints_seen": hint}, nil
}

func trimRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func calendarFillPlan(c *Ctx) (any, error) {
	from := jx.Int(c.In, "from")
	if from == 0 {
		from = now()
	}
	to := jx.Int(c.In, "to")
	if to == 0 {
		to = now() + 7*86400
	}
	if to <= from || to-from > 31*86400 {
		return nil, fail(400, "Период плана — не больше 31 дня.")
	}
	wanted := jx.Strs(c.In, "channels")
	var chans []*posta.Channel
	for _, ch := range c.U.TelegramChannels() {
		if len(wanted) == 0 || contains(wanted, ch.ID) {
			chans = append(chans, ch)
		}
	}
	plan := c.U.CalendarFillPlan(chans, from, to, jx.Bool(c.In, "include_rest"), c.U.ProposalItems(c.U.History()), c.U.Outbox())
	return ok(jx.M{"plan": plan}), nil
}

func telegramCancelOne(c *Ctx, id string) error {
	u := c.U
	var q jx.M
	for _, e := range u.Outbox() {
		if jx.Str(e, "id") == id {
			q = e
		}
	}
	switch jx.Str(q, "status") {
	case "sending":
		return fail(409, "Пост уже отправляется — отменить нельзя.")
	case "queued", "failed":
		if !u.OutboxRemovePost(id) {
			return fail(404, "Этого поста уже нет в очереди.")
		}
		return nil
	case "telegram":
		ch := u.Channel(jx.Str(q, "channel"))
		if ch == nil {
			return fail(409, "Канал недоступен. Подключите его или отмените пост в Telegram.")
		}
		{
			var ids []int
			for _, v := range jx.List(q, "tg_ids") {
				ids = append(ids, int(jx.ToInt(v)))
			}
			if len(ids) == 0 {
				return fail(409, "Нет идентификаторов отложенного поста. Проверьте его в Telegram.")
			}
			if err := u.TelegramUserCancel(ch, ids); err != nil {
				return fail(502, "Не удалось убрать пост из отложенных в Telegram: "+err.Error()+" Удалите его в канале вручную («Отложенные»).")
			}
		}
	}
	if !u.TelegramUnqueuePost(id) {
		return fail(404, "Этого поста уже нет в очереди: возможно, он отправлен.")
	}
	return nil
}

func telegramCancel(c *Ctx) (any, error) {
	u := c.U
	id := c.Str("id")
	if !postIDRe.MatchString(id) {
		return nil, fail(400, "Некорректный номер поста.")
	}
	queue := u.Outbox()
	group := ""
	for _, e := range queue {
		if jx.Str(e, "id") == id {
			group = jx.Str(e, "group")
		}
	}
	ids := []string{id}
	if !jx.Bool(c.In, "only") && group != "" {
		ids = nil
		for _, e := range queue {
			if jx.Str(e, "group") == group {
				ids = append(ids, jx.Str(e, "id"))
			}
		}
	}
	var records []string
	for _, e := range queue {
		if contains(ids, jx.Str(e, "id")) && jx.Str(e, "record") != "" && !contains(records, jx.Str(e, "record")) {
			records = append(records, jx.Str(e, "record"))
		}
	}
	cancelled := 0
	errs := []jx.M{}
	for _, one := range ids {
		if err := telegramCancelOne(c, one); err != nil {
			if one == id {
				return nil, err
			}
			errs = append(errs, jx.M{"id": one, "error": err.Error()})
			continue
		}
		cancelled++
	}
	for _, key := range records {
		still := false
		for _, e := range u.Outbox() {
			if jx.Str(e, "record") == key {
				still = true
			}
		}
		if !still {
			u.ContentUnmarkPosted(key)
		}
	}
	return ok(jx.M{"cancelled": cancelled, "errors": errs}), nil
}
