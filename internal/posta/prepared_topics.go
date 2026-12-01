package posta

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"strings"
	"time"

	"posta/internal/jx"
)

type preparedTopic struct {
	Title, Description string
	Queries            []string
	Formats            []string
	Boundary           string
}

// Published collections are finite scheduling targets, not a restriction on
// free search. Each collection has explicit content formats and its own stock.
var preparedTopics = []preparedTopic{
	{"Юмор и развлечения", "Мемы, комедийные скетчи, пранки и забавные ситуации из жизни.", []string{"мемы", "комедийный скетч", "смешные видео", "забавные ситуации"}, []string{"мем", "скетч", "пранк", "забавная ситуация"}, "Для положительного решения определи саму шутку или комическое событие. Новость о мемах, пустой шаблон, обычная реакция или упоминание мемкоина не годятся."},
	{"Лайфстайл", "Личные влоги, распаковки, повседневная рутина, путешествия и личные истории.", []string{"личный влог", "распаковка", "влог путешествие", "история из жизни"}, []string{"личный влог", "распаковка вещи", "повседневная рутина", "личное путешествие", "история из жизни"}, "Нужны конкретные действия, наблюдения или переживания реального автора. Голое приветствие, призыв подписаться, гороскоп, пересказ мифа или сюжета игры сами по себе не годятся."},
	{"Образование и саморазвитие", "Практические лайфхаки, сложные темы простым языком, изучение языков, психология и финансовая грамотность.", []string{"научпоп", "изучение языка", "практическая психология", "финансовая грамотность"}, []string{"практический совет", "объяснение явления", "урок языка", "практическая психология", "финансовая грамотность"}, "Публикация сама даёт ответ, объясняет принцип или учит действию. Вопрос без ответа, анонс лекции и ссылка с обещанием объяснения не годятся. Если доступно само обучающее видео, оцени его содержание."},
	{"Красота, мода и здоровье", "Обзоры косметики, уроки макияжа, подборки образов, тренировки и питание.", []string{"урок макияжа", "обзор косметики", "модные образы", "домашняя тренировка", "правильное питание"}, []string{"обзор косметики", "урок макияжа или ухода", "подборка образов", "тренировка", "практика питания"}, "Нужны конкретная оценка продукта, показ образа, упражнение или применимый совет по уходу или питанию. Для практики питания пост должен объяснять конкретный выбор в рационе, состав порции или пищевую ценность. Ингредиенты, вкусовые качества и шаги рецепта сами по себе не годятся. Объявление о продаже, отвлечённая новость или цитата о красоте не годятся."},
	{"Еда и кулинария", "Быстрые рецепты, обзоры ресторанов и уличной еды, кулинарные и фуд-челленджи.", []string{"быстрые рецепты", "уличная еда", "обзор ресторана", "кулинария"}, []string{"рецепт или способ приготовления", "обзор заведения или блюда", "уличная еда", "кулинарный челлендж"}, "Для рецепта нужны действия по приготовлению, для обзора — наблюдения о блюде или опыт посещения. Новость об открытии, афиша с меню, отраслевые награды и обсуждение здоровья сами по себе не годятся."},
}

func preparedTopicByTitle(title string) *preparedTopic {
	for i := range preparedTopics {
		if literalIntentKey(title) == literalIntentKey(preparedTopics[i].Title) {
			return &preparedTopics[i]
		}
	}
	return nil
}

func IsPreparedTopic(title string) bool { return preparedTopicByTitle(title) != nil }

func preparedTopicProfile(title string) *TopicProfile {
	topic := preparedTopicByTitle(title)
	if topic == nil {
		return nil
	}
	return &TopicProfile{OpenIntent: openSearchProfileKey(topic.Title), V: TopicProfileVersion, Smart: true,
		Criteria: topic.Description + " Перечисленные виды контента — допустимые альтернативы.",
		Question: "Соответствует ли сама публикация теме «" + topic.Title + "» и одному из её форматов?",
		Queries:  append([]string(nil), topic.Queries...)}
}

type preparedReceiverContextKey struct{}

func preparedReceiver(ctx context.Context) string {
	owner, _ := ctx.Value(preparedReceiverContextKey{}).(string)
	return owner
}

// The count is a recently measured shared baseline; delivery always rechecks
// saved decisions, local media and this recipient's filters and repeat memory.
func preparedCollectionSelectable(row jx.M, enabled bool) bool {
	return enabled && jx.Bool(row, "enabled") && jx.Int(row, "checked_at") > 0 && jx.Int(row, "ready_count") > 0
}

func preparedCollectionReady(row jx.M, enabled bool) bool {
	return preparedCollectionSelectable(row, enabled) && !jx.Bool(row, "stale") && jx.Int(row, "ready_count") >= 50
}

func (u *U) PreparedTopics() jx.M {
	enabled := u.TBool("public_warmup_enabled") && u.TBool("autopilot_auto")
	byTitle := map[string]jx.M{}
	for _, row := range u.publicWarmStatus() {
		byTitle[jx.Str(row, "query")] = row
	}
	collections := make([]jx.M, 0, len(preparedTopics))
	for _, topic := range preparedTopics {
		row := byTitle[topic.Title]
		collections = append(collections, jx.M{"topic": topic.Title, "description": topic.Description,
			"selectable": preparedCollectionSelectable(row, enabled), "ready": preparedCollectionReady(row, enabled), "ready_count": jx.Int(row, "ready_count"),
			"target": 100, "checked_at": jx.Int(row, "checked_at"), "stale": jx.Bool(row, "stale")})
	}
	return jx.M{"collections": collections, "minimum_ready": 50, "target": 100}
}

// Copy existing, independently assessed stock to one recipient immediately.
// No external requests or model calls, and no search job is claimed or stopped.
func (u *U) HydratePreparedTopic(topic string) (int, error) {
	prepared := preparedTopicByTitle(topic)
	if prepared == nil || u.ID == "" {
		return 0, nil
	}
	if !u.TBool("public_warmup_enabled") || !u.TBool("autopilot_auto") {
		return 0, nil
	}
	key := autopilotTopicKey(prepared.Title)
	var enabled bool
	if err := u.DB.Pool.QueryRow(u.Ctx, `SELECT enabled FROM public_warm_profiles WHERE topic_key=$1`, key).Scan(&enabled); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil
		}
		return 0, err
	}
	if !enabled {
		return 0, nil
	}
	return u.hydrateSavedTopic(prepared.Title)
}

// Reuse only results for this exact intent. A semantic neighbour can be a
// retrieval candidate, but cannot inherit another query's acceptance verdict.
func (u *U) HydrateSavedTopic(topic string) (int, error) {
	if IsPreparedTopic(topic) {
		return u.HydratePreparedTopic(topic)
	}
	if u.ID == "" || !u.TBool("autopilot_auto") || u.TopicIsRestricted(topic) {
		return 0, nil
	}
	return u.hydrateSavedTopic(topic)
}

func (u *U) hydrateSavedTopic(topic string) (int, error) {
	key := autopilotTopicKey(topic)
	// An existing pause or mode choice remains authoritative. Initial
	// selection subscribes to a 100-post buffer, not the old 15-post default.
	_, err := u.DB.Pool.Exec(u.Ctx, `INSERT INTO source_autopilot_demands(user_id,topic_key,topic,mode,posts_per_day,horizon_days,updated_at)
		VALUES($1,$2,$3,'auto',5,20,$4) ON CONFLICT(user_id,topic_key) DO NOTHING`, u.ID, key, topic, now())
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(u.Ctx, 15*time.Second)
	defer cancel()
	ctx = context.WithValue(ctx, preparedReceiverContextKey{}, u.ID)
	job := &autopilotJob{Scope: autopilotAutoScope, Kind: autopilotAutoKind, TopicKey: key, Topic: topic}
	err = u.App.deliverAutopilotTopicContent(ctx, job)
	if err != nil && !errors.Is(err, errAutopilotSourceOverride) && !errors.Is(err, errAutopilotSourceChanged) {
		return 0, err
	}
	if !strings.EqualFold(u.CurrentTopic(), topic) {
		return 0, nil
	}
	return u.AutopilotAvailableSupply(topic)
}

// A prepared shelf may contain several independently assessed posts from one
// publisher, but no publisher supplies more than a tenth of a full shelf.
func preparedSourceLimit(target int) int { return max(1, min(10, (target+9)/10)) }

func topicSourcePoolLimit(topic string, perSource, target, current int) int {
	if IsPreparedTopic(topic) {
		return preparedSourceLimit(target)
	}
	return sourcePoolLimit(perSource, target, current)
}

func preparedStockCount(items []jx.M, target int) int {
	seen, authors := map[string]bool{}, map[string]int{}
	count := 0
	for _, item := range items {
		source := ContentSourceKey(item)
		keys := repeatKeys(item)
		duplicate := false
		for _, key := range keys {
			if seen[key] {
				duplicate = true
			}
		}
		if source == "" || len(keys) == 0 || duplicate || authors[source] >= preparedSourceLimit(target) {
			continue
		}
		for _, key := range keys {
			if key != "" {
				seen[key] = true
			}
		}
		authors[source]++
		count++
	}
	return count
}
