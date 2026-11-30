package web

import (
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"posta/internal/jx"
	"posta/internal/posta"
)

// Вкладка «Источники», «Свой контент», «Лучшие посты», «Зеркало», ролики по кнопке.

func init() {
	get("source_autopilot_status", func(c *Ctx) (any, error) { if err := ownerOnly(c); err != nil { return nil, err }; return c.U.SourceAutopilotStatus() })
	get("source_autopilot_sources", func(c *Ctx) (any, error) {
		if err := ownerOnly(c); err != nil { return nil, err }
		limit, _ := strconv.Atoi(c.Q("limit"))
		return c.U.SourceAutopilotSources(c.Q("topic"), c.Q("mode"), c.Q("state"), c.Q("after"), limit)
	})
	get("source_autopilot_history", func(c *Ctx) (any, error) {
		if err := ownerOnly(c); err != nil { return nil, err }
		before, err := strconv.ParseInt(c.Q("before"), 10, 64)
		if err != nil && c.Q("before") != "" {
			return nil, fail(400, "Некорректный курсор истории.")
		}
		limit, _ := strconv.Atoi(c.Q("limit"))
		return c.U.SourceAutopilotHistory(c.Q("topic"), c.Q("mode"), before, limit)
	})
	post("source_autopilot_demand", func(c *Ctx) (any, error) {
		if err := ownerOnly(c); err != nil { return nil, err }
		if err := c.U.SourceAutopilotDemandSave(c.Str("topic"), c.Str("mode"), jx.Float(c.In, "posts_per_day"), jx.Float(c.In, "horizon_days")); err != nil {
			return nil, err
		}
		return c.U.SourceAutopilotStatus()
	})
	post("source_personal_blog_mode", func(c *Ctx) (any, error) {
		if err := ownerOnly(c); err != nil { return nil, err }
		if err := c.U.SavePersonalBlogMode(c.Str("topic"), c.Str("mode")); err != nil {
			return nil, err
		}
		return c.U.SourceAutopilotStatus()
	})
	post("source_autopilot_request", func(c *Ctx) (any, error) {
		if err := ownerOnly(c); err != nil { return nil, err }
		if err := c.U.SourceAutopilotRequest(c.Str("topic")); err != nil {
			return nil, err
		}
		return c.U.SourceAutopilotStatus()
	})
	post("source_autopilot_pause", func(c *Ctx) (any, error) {
		if err := ownerOnly(c); err != nil { return nil, err }
		if err := c.U.SourceAutopilotPause(c.Str("topic"), jx.Bool(c.In, "paused")); err != nil {
			return nil, err
		}
		return c.U.SourceAutopilotStatus()
	})
	post("rss_source_title", func(c *Ctx) (any, error) {
		u, cancel := c.userDetached(30 * time.Second)
		defer cancel()
		name, err := u.RSSSourceTitle(c.Str("source_id"))
		if err != nil {
			return nil, err
		}
		return jx.M{"name": name}, nil
	})
	// реестр проверенных источников: «Проверенные» на вкладке «Источники»
	get("registry_list", func(c *Ctx) (any, error) {
		topic := ""
		if c.Q("only_topic") == "1" {
			topic = c.U.CurrentTopic()
		}
		rows, counts, err := c.U.RegistryList(c.Q("status"), c.Q("platform"), topic, c.Q("q"))
		if err != nil {
			return nil, err
		}
		return jx.M{"rows": rows, "counts": counts, "topic": c.U.CurrentTopic()}, nil
	})
	registrySID := regexp.MustCompile(`^[a-z0-9]+:\S{1,600}$`)
	muteSID := regexp.MustCompile(`^[a-z]+:\S{1,600}$`)
	importLines := regexp.MustCompile(`\r?\n`)
	post("registry_readd", func(c *Ctx) (any, error) {
		if err:=ownerOnly(c);err!=nil{return nil,err}
		if !registrySID.MatchString(c.Str("source_id")) {
			return nil, fail(400, "Некорректный источник.")
		}
		if err := topicAvailable(c); err != nil {
			return nil, err
		}
		return ok(nil), c.U.RegistryReadd(c.Str("source_id"))
	})
	post("registry_forget", func(c *Ctx) (any, error) {
		if err:=ownerOnly(c);err!=nil{return nil,err}
		if !registrySID.MatchString(c.Str("source_id")) {
			return nil, fail(400, "Некорректный источник.")
		}
		return ok(nil), c.U.RegistryForget(c.Str("source_id"))
	})
	post("source_mute", func(c *Ctx) (any, error) {
		sid := c.Str("source_id")
		if !muteSID.MatchString(sid) {
			return nil, fail(400, "Некорректный источник.")
		}
		topic, err := sourceMutationTopic(c)
		if err != nil {
			return nil, err
		}
		on := jx.Bool(c.In, "on")
		return ok(jx.M{"source_id": sid, "on": on}), c.U.SourceOverrideSetFor(topic, sid, on)
	})
	post("source_personal_pin", func(c *Ctx) (any, error) {
		sid := c.Str("source_id")
		if !registrySID.MatchString(sid) {
			return nil, fail(400, "Некорректный источник.")
		}
		topic, err := sourceMutationTopic(c)
		if err != nil {
			return nil, err
		}
		return ok(nil), c.U.SourcePersonalPinFor(topic, sid, jx.Bool(c.In, "pinned"))
	})
	get("topic_sources", func(c *Ctx) (any, error) {
		topic := c.U.CurrentTopic()
		if c.Q("summary") == "1" {
			return jx.M{"topic": topic, "counts": c.U.TopicSourceCountsFor(topic)}, nil
		}
		var info any
		if e := c.U.TopicLookup(topic); e != nil {
			info = c.U.TopicPublic(e, c.A.Catalog())
		}
		return jx.M{"topic": topic, "topic_info": info, "sources": c.U.TopicSourcesFor(topic)}, nil
	})
	post("remove_topic_source", func(c *Ctx) (any, error) {
		topic, err := sourceMutationTopic(c)
		if err != nil {
			return nil, err
		}
		return ok(nil), c.U.RemoveTopicSourceFor(topic, c.Str("platform"), c.Str("id"), c.Str("name"))
	})
	post("add_topic_source", func(c *Ctx) (any, error) {
		link := c.Str("link")
		if len([]rune(link)) > posta.SourceAddMaxLink {
			return nil, fail(400, "Ссылка слишком длинная.")
		}
		topic, err := sourceMutationTopic(c)
		if err != nil {
			return nil, err
		}
		if c.U.TopicSaveDenied(topic) != "" {
			return nil, fail(400, "Тема недоступна: выберите другую тему.")
		}
		u, cancel := c.userDetached(3 * time.Minute)
		defer cancel()
		r, err := u.SourceAddManual(link, topic)
		if err != nil {
			return nil, err
		}
		return ok(r), nil
	})
	post("own_upload", ownUpload)
	post("own_import_csv", ownImportCSV)
	post("own_import_x", func(c *Ctx) (any, error) {
		var links []string
		if l := jx.Strs(c.In, "links"); len(l) > 0 {
			links = l
		} else {
			links = importLines.Split(c.Str("links"), -1)
		}
		u, cancel := c.userDetached(3 * time.Minute)
		defer cancel()
		r, err := u.XImportLinks(links)
		if err != nil {
			return nil, err
		}
		return ok(r), nil
	})
	post("own_import_yadisk", func(c *Ctx) (any, error) {
		u, cancel := c.userDetached(2 * time.Minute)
		defer cancel()
		r, err := u.OwnImportYadisk(c.Str("url"))
		if err != nil {
			return nil, err
		}
		return ok(r), nil
	})
	get("best_posts", func(c *Ctx) (any, error) {
		if err := topicAvailable(c); err != nil {
			return nil, err
		}
		link := strings.TrimSpace(c.Q("link"))
		if link == "" || len([]rune(link)) > posta.SourceAddMaxLink {
			return nil, fail(400, "Вставьте ссылку на канал, паблик или группу.")
		}
		typ := c.Q("type")
		if typ == "" {
			typ = "any"
		}
		if !contains([]string{"any", "photo", "album", "video"}, typ) {
			return nil, fail(400, "Неизвестный тип постов.")
		}
		days, _ := strconv.Atoi(c.Q("days"))
		if days == 0 {
			days = 7
		}
		by := c.Q("sort")
		if by == "" {
			by = "date"
		}
		phrase := strings.TrimSpace(c.Q("phrase"))
		if r := []rune(phrase); len(r) > 100 {
			phrase = string(r[:100])
		}
		u, cancel := c.userDetached(3 * time.Minute)
		defer cancel()
		r, err := u.BestPostsSearch(link, days, by, typ, phrase)
		if err != nil {
			return nil, err
		}
		return ok(posta.BestPostsPublic(r)), nil
	})
	post("best_posts_take", func(c *Ctx) (any, error) {
		if err := topicAvailable(c); err != nil {
			return nil, err
		}
		u, cancel := c.userDetached(5 * time.Minute)
		defer cancel()
		n, err := u.BestPostsTake(c.Str("key"), jx.Strs(c.In, "tokens"))
		if err != nil {
			return nil, err
		}
		return ok(jx.M{"added": n}), nil
	})
	get("mirror_list", func(c *Ctx) (any, error) { return ok(jx.M{"mirrors": c.U.MirrorList()}), nil })
	post("mirror_save", func(c *Ctx) (any, error) {
		if err := topicAvailable(c); err != nil {
			return nil, err
		}
		m, err := c.U.MirrorSave(c.In)
		if err != nil {
			return nil, err
		}
		return ok(jx.M{"mirror": m}), nil
	})
	post("mirror_delete", func(c *Ctx) (any, error) {
		c.U.MirrorDelete(c.Str("id"))
		return ok(nil), nil
	})
	post("translate_text", func(c *Ctx) (any, error) {
		text := strings.TrimSpace(c.Str("text"))
		if text == "" || !jx.Bool(c.U.Settings(), "auto_translate") {
			return jx.M{}, nil
		}
		hit := c.U.TranslateToRussian(text, 6*time.Second)
		if hit == nil || !hit.OK || hit.Text == "" {
			return jx.M{}, nil
		}
		return jx.M{"text": hit.Text, "lang": hit.Lang, "note": "Переведено с " + posta.LanguageNameGenitive(hit.Lang)}, nil
	})
	post("video_fetch", videoFetch)
	get("video_status", videoStatus)
	post("telegram_video_fetch", func(c *Ctx) (any, error) {
		if posta.VideoPageVia(c.Str("url")) != "tgu" {
			return nil, fail(400, "Нужен адрес поста Telegram: https://t.me/канал/номер.")
		}
		return videoFetch(c)
	})
	get("telegram_video_status", func(c *Ctx) (any, error) {
		if posta.VideoPageVia(c.Q("url")) != "tgu" {
			return nil, fail(400, "Нужен адрес поста Telegram: https://t.me/канал/номер.")
		}
		return videoStatus(c)
	})
}

// Bind every write to the same topic snapshot that was checked at request
// entry. A stale browser card cannot silently operate on a different topic.
func sourceMutationTopic(c *Ctx) (string, error) {
	topic := c.U.CurrentTopic()
	if expected, supplied := c.In["expected_topic"]; supplied && jx.ToStr(expected) != topic {
		return "", fail(409, "Тема изменилась. Обновите список источников.")
	}
	return topic, nil
}

func topicAvailable(c *Ctx) error {
	if t := c.U.CurrentTopic(); c.U.TopicSaveDenied(t) != "" {
		return fail(400, "Тема «"+t+"» недоступна: выберите другую тему.")
	}
	return nil
}

func now() int64 { return time.Now().Unix() }

// parseUploadForm bounds the whole request, including chunked uploads and
// non-file fields. ParseMultipartForm's argument is only a memory threshold.
func parseUploadForm(c *Ctx, maxTotal, memory int64) error {
	if c.R.ContentLength > maxTotal {
		return fail(413, "Слишком много за раз: уберите часть файлов.")
	}
	c.R.Body = http.MaxBytesReader(c.W, c.R.Body, maxTotal)
	if err := c.R.ParseMultipartForm(memory); err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			return fail(413, "Слишком много за раз: уберите часть файлов.")
		}
		return fail(400, "Не удалось прочитать загрузку.")
	}
	return nil
}

// multipartFiles copies uploads into independent temporary paths. Cleanup
// owns both the parsed form and every copied file, even on an early failure.
func multipartFiles(c *Ctx, field string, maxTotal int64) ([]posta.Upload, func(), error) {
	var paths []string
	cleanup := func() {
		for _, path := range paths {
			os.Remove(path)
		}
		if c.R.MultipartForm != nil {
			c.R.MultipartForm.RemoveAll()
		}
	}
	if err := parseUploadForm(c, maxTotal, 32<<20); err != nil {
		return nil, cleanup, err
	}
	var out []posta.Upload
	for _, fh := range c.R.MultipartForm.File[field] {
		f, err := fh.Open()
		if err != nil {
			out = append(out, posta.Upload{Name: fh.Filename, Err: "Не удалось загрузить файл."})
			continue
		}
		tmp, err := os.CreateTemp("", "posta-upload-")
		if err != nil {
			f.Close()
			return nil, cleanup, err
		}
		paths = append(paths, tmp.Name())
		_, copyErr := io.Copy(tmp, f)
		f.Close()
		closeErr := tmp.Close()
		if copyErr != nil || closeErr != nil {
			return nil, cleanup, errors.Join(copyErr, closeErr)
		}
		out = append(out, posta.Upload{Name: fh.Filename, Path: tmp.Name()})
	}
	return out, cleanup, nil
}

func ownUpload(c *Ctx) (any, error) {
	files, cleanup, err := multipartFiles(c, "files", 200<<20)
	defer cleanup()
	if err != nil {
		return nil, err
	}
	u, cancel := c.userDetached(2 * time.Minute)
	defer cancel()
	r, err := u.OwnUpload(files, c.R.FormValue("text"), c.R.FormValue("album") == "1")
	if err != nil {
		return nil, err
	}
	return ok(r), nil
}

func ownImportCSV(c *Ctx) (any, error) {
	files, cleanup, err := multipartFiles(c, "csv", 4<<20)
	defer cleanup()
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fail(400, "Выберите CSV-файл.")
	}
	data, err := os.ReadFile(files[0].Path)
	if err != nil {
		return nil, fail(400, "Не удалось загрузить файл.")
	}
	u, cancel := c.userDetached(5 * time.Minute)
	defer cancel()
	r, err := u.OwnImportCSV(data)
	if err != nil {
		return nil, err
	}
	return ok(r), nil
}

const tguNoAccountText = "Для больших видео подключите личный аккаунт Telegram: Личный кабинет → Соцсети."

func videoFetch(c *Ctx) (any, error) {
	link := c.Str("url")
	via := posta.VideoPageVia(link)
	if via == "" {
		return nil, fail(400, "Нужен адрес поста Telegram, видео TikTok или ролика YouTube (watch или Shorts).")
	}
	if via == "tgu" && !c.U.TelegramUserConnected() {
		return nil, fail(409, tguNoAccountText)
	}
	state, limited := c.A.VideoFetchEnqueue(c.R.Context(), link, via, c.U.ID, true)
	if limited {
		return nil, fail(429, "Уже скачивается максимум роликов с этого сайта: дождитесь, пока они закончатся.")
	}
	return state, nil
}

func videoStatus(c *Ctx) (any, error) {
	link := c.Q("url")
	if posta.VideoPageVia(link) == "" {
		return nil, fail(400, "Нужен адрес поста Telegram, видео TikTok или ролика YouTube (watch или Shorts).")
	}
	st := c.A.VideoPreviewStatus(c.R.Context(), link, c.U.ID)
	st["progress"] = c.A.VideoProgressPublic(c.R.Context(), c.U.ID, posta.VideoPreviewKey(link))
	return st, nil
}
