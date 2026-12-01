package web

import (
	"sort"

	"posta/internal/jx"
	"posta/internal/posta"
)

func init() {
	get("settings", settings)
	get("prepared_topics", func(c *Ctx) (any, error) { return c.U.PreparedTopics(), nil })
	get("topic_record", topicRecord)
	get("topics", func(c *Ctx) (any, error) {
		var cur any
		if e := c.U.TopicLookup(c.U.CurrentTopic()); e != nil {
			cur = e.ID
		}
		return jx.M{"current": cur, "topics": topicsPublicList(c.U)}, nil
	})
	post("save_topic", saveTopic)
	post("save_second_topic", saveSecondTopic)
	post("save_query", saveQuery)
	post("save_filters", saveFilters)
	post("adult_allow", adultAllow)
	post("topic_reprofile", func(c *Ctx) (any, error) {
		e := c.U.VisibleSearchProfileByID(c.Str("id"))
		if e == nil {
			return nil, fail(400, "Такой темы нет.")
		}
		cp := *e
		cp.Profile = nil
		_, err := c.A.TopicSave(c.R.Context(), &cp)
		return ok(nil), err
	})
	get("topic_info", topicInfo)
	post("topic_format_save", topicFormatSave)
}

func settings(c *Ctx) (any, error) {
	u := c.U
	topic := u.CurrentTopic()
	var info any
	if e := c.A.TopicEnsure(c.R.Context(), topic); e != nil {
		info = u.TopicPublic(e, nil)
	}
	return jx.M{"topic": topic, "topic2": u.CurrentTopic2(), "query": u.CurrentQuery(), "topic_info": info, "filters": u.ContentFilterValues(),
		"adult_allowed": u.AdultAllowed(), "adult_available": c.A.TBool("adult_available"),
		"background_content_enabled": u.BackgroundContentEnabled(), "personal_blog_mode": u.PersonalBlogMode(topic)}, nil
}

func topicRecord(c *Ctx) (any, error) {
	e := c.U.VisibleSearchProfileByID(c.Q("id"))
	if e == nil {
		return nil, fail(404, "Такой темы нет.")
	}
	summary := c.U.TopicPublic(e, c.A.Catalog())
	return jx.M{"topic": summary, "summary": summary, "health": c.U.TopicHealthPublic(e.Title)}, nil
}

func topicsPublicList(u *posta.U) []jx.M {
	out := u.TopicsPublic(u.VisibleSearchProfiles(), u.Catalog())
	sort.SliceStable(out, func(i, j int) bool {
		return jx.Str(out[i], "title") < jx.Str(out[j], "title")
	})
	if out == nil {
		out = []jx.M{}
	}
	return out
}

func saveTopic(c *Ctx) (any, error) {
	u := c.U
	typed := posta.NormalizeTopic(c.Str("topic"))
	prepared := jx.Bool(c.In, "prepared")
	if prepared && !posta.IsPreparedTopic(typed) {
		return nil, fail(400, "Такой подготовленной темы нет.")
	}
	if typed == "" {
		return nil, fail(400, "Тема поиска не может быть пустой.")
	}
	if d := u.TopicSaveDenied(typed); d != "" {
		return nil, fail(409, d)
	}
	previous := u.CurrentTopic()
	stopped := !u.TopicSame(typed, previous) && c.A.StopParser(u.ID)
	res := u.TopicResolve(typed, prepared || jx.Bool(c.In, "force_new"))
	if res.Topic == nil {
		if stopped {
			u.StartParser(true)
		}
		return nil, fail(500, "Не удалось сохранить поисковый профиль.")
	}
	if d := u.TopicSaveDenied(res.Topic.Title); d != "" {
		if stopped {
			u.StartParser(true)
		}
		return nil, fail(409, d)
	}
	topic := res.Topic.Title
	changes := jx.M{"topic": topic}
	if prepared {
		changes["topic2"], changes["query"] = "", ""
	}
	if err := u.SaveSettings(changes); err != nil {
		if stopped {
			u.StartParser(true)
		}
		return nil, err
	}
	preparedCount, hydrateErr := u.HydrateSavedTopic(topic)
	if hydrateErr != nil && prepared {
		return nil, fail(503, "Не удалось загрузить готовую подборку. Повторите выбор темы.")
	}
	lacks := u.TopicLacksSources(c.A.Catalog(), topic)
	parser := "unchanged"
	changed := !u.TopicSame(topic, previous)
	// Each exact profile has its own visibility filter and quota. Switching
	// the active query must not delete another profile's saved supply.
	if (changed || stopped) && u.ContentPoolNeedsFill(u.SearchTopicKey()) {
		parser = u.StartParser(true)
	}
	return ok(jx.M{"topic": topic, "parser": parser, "typed": typed, "matched": res.Matched, "created": res.Created, "ai": res.AI, "discovery": lacks,
		"prepared_count": preparedCount, "ready_count": preparedCount, "topic_info": u.TopicPublic(res.Topic, nil)}), nil
}

func saveSecondTopic(c *Ctx) (any, error) {
	u := c.U
	typed := posta.NormalizeTopic(c.Str("topic2"))
	if d := u.TopicSaveDenied(typed); d != "" {
		return nil, fail(409, d)
	}
	topic2 := ""
	if typed != "" {
		res := u.TopicResolve(typed, false)
		if res.Topic == nil {
			return nil, fail(500, "Не удалось сохранить поисковый профиль.")
		}
		topic2 = res.Topic.Title
	}
	if d := u.TopicSaveDenied(topic2); d != "" {
		return nil, fail(409, d)
	}
	if topic2 != "" && u.TopicSame(topic2, u.CurrentTopic()) {
		return nil, fail(400, "Вторая тема совпадает с первой.")
	}
	if u.TopicSame(topic2, u.CurrentTopic2()) {
		return ok(jx.M{"topic2": topic2, "parser": "unchanged"}), nil
	}
	if err := u.SaveSettings(jx.M{"topic2": topic2}); err != nil {
		return nil, err
	}
	return ok(jx.M{"topic2": topic2, "parser": u.RestartParser()}), nil
}

func saveQuery(c *Ctx) (any, error) {
	u := c.U
	q := posta.NormalizeOpenQuery(c.Str("query"))
	if d := u.TopicSaveDenied(q); d != "" {
		return nil, fail(409, d)
	}
	if u.TopicSame(q, u.CurrentQuery()) {
		return ok(jx.M{"query": q, "parser": "unchanged"}), nil
	}
	if err := u.SaveSettings(jx.M{"query": q}); err != nil {
		return nil, err
	}
	// новый запрос: текущий проход по старому останавливается (до 5 с) и сразу стартует новый, без паузы между проходами
	return ok(jx.M{"query": q, "parser": u.RestartParser()}), nil
}

func saveFilters(c *Ctx) (any, error) {
	u := c.U
	before := u.ContentFilterValues()
	changes := jx.M{}
	for k := range before {
		if v, has := c.In[k]; has {
			changes[k] = jx.Truthy(v)
		}
	}
	if err := u.SaveSettings(changes); err != nil {
		return nil, err
	}
	after := u.ContentFilterValues()
	same := true
	for k := range after {
		if k != "auto_translate" && jx.Bool(after, k) != jx.Bool(before, k) {
			same = false
		}
	}
	if same {
		return ok(jx.M{"filters": after, "parser": "unchanged"}), nil
	}
	return ok(jx.M{"filters": after, "parser": u.StartParser(true)}), nil
}

func adultAllow(c *Ctx) (any, error) {
	u := c.U
	allowed := jx.Bool(c.In, "allowed")
	if allowed && !c.A.TBool("adult_available") {
		return nil, fail(403, "Контент 18+ на этом сайте выключен.")
	}
	if err := u.SetAdultAllowed(allowed); err != nil {
		return nil, err
	}
	reset := !allowed && u.TopicIsRestricted(u.CurrentTopic())
	if reset {
		c.A.StopParser(u.ID)
		u.SaveSettings(jx.M{"topic": c.A.TStr("default_topic")})
	}
	return ok(jx.M{"adult_allowed": allowed, "topic_reset": reset}), nil
}

func topicInfo(c *Ctx) (any, error) {
	u := c.U
	topic := u.CurrentTopic()
	children := []jx.M{}
	total := 0
	var parent any
	return jx.M{"topic": topic, "format": u.TopicFormatOf(topic), "overridden": u.TopicFormatOverridden(topic), "children": children, "children_total": total, "parent": parent}, nil
}

func topicFormatSave(c *Ctx) (any, error) {
	u := c.U
	err := u.TopicFormatSave(u.CurrentTopic(), jx.M{"media": c.In["media"], "text": c.In["text"], "judge": c.In["judge"]}, jx.Bool(c.In, "reset"))
	if err != nil {
		return nil, err
	}
	return ok(jx.M{"format": u.TopicFormatOf(u.CurrentTopic())}), nil
}
