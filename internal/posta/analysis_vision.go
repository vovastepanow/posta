package posta

import (
	"errors"
	"strings"

	"posta/internal/config"
	"posta/internal/imgx"
	"posta/internal/jx"
	"posta/internal/llm"
)

// JokePresent — «есть ли шутка, понятная без додумывания» (вероятность «да» ≥ JokeYesMin). Нет ответа — не подтверждена.
func (u *U) JokePresent(img []byte, private bool) bool {
	seed := config.AnalysisSeed
	r, err := u.LLM.Generate(u.Ctx, &llm.Request{Role: llm.RoleJudge, EditorialPost: true, Prompt: u.prompt("joke", nil),
		Images: [][]byte{img}, MaxTokens: 4, Temperature: 0, Seed: &seed, Logprobs: true, TopLogprobs: 10, UserID: u.ID, Private: private})
	if err != nil {
		return false
	}
	score := llm.YesProbability(r.Logprobs)
	if score == nil {
		w := strings.ToLower(strings.Trim(strings.TrimSpace(r.Text), " \t\n\"'«»*.,!"))
		switch {
		case strings.HasPrefix(w, "да"), strings.HasPrefix(w, "yes"):
			v := 100
			score = &v
		case strings.HasPrefix(w, "нет"), strings.HasPrefix(w, "no"):
			v := 0
			score = &v
		}
	}
	return score != nil && *score >= config.JokeYesMin
}

// analysisPrivate — чувствительные записи и темы анализируются приватно.
func (u *U) analysisPrivate(topic string, item jx.M) bool {
	if u.TopicIsRestricted(topic) {
		return true
	}
	return item != nil && (u.ContentIsAdult(item) || sourceReviewSensitive(item) || strings.HasPrefix(ContentSourceKey(item), "own:"))
}

// AnalyzeContentWithVision — полный анализ картинки или кадров одного видео. С размышлениями, если просили; не вышло — без них.
func (u *U) AnalyzeContentWithVision(images [][]byte, caption string, h History, topic string, video *Storyboard, think bool, context string, item jx.M, fullObservation ...bool) (Analysis, error) {
	if video != nil && len(images) < 2 {
		video = nil
	}
	prompt := u.editableVisionPrompt(topic, strings.TrimSpace(caption), h, video, context, visualEvidenceDescription(item, len(images), video, fullObservation...))
	private := u.analysisPrivate(topic, item)
	var encoded [][]byte
	if video != nil {
		encoded = StoryboardSheets(images)
	} else {
		side := config.AnalysisImageMaxSide
		if p, _, _ := u.LLM.Resolve(u.Ctx, llm.RoleAnalysis); p.Provider == "ollama" && strings.Contains(p.Model, "2b") {
			side = config.FixedCostImageMaxSide
		}
		for _, image := range images {
			encoded = append(encoded, imgx.Shrink(image, side, 88, false))
		}
	}
	query := u.editorialRefinement(topic)
	type attempt struct {
		think  bool
		tokens int
	}
	var attempts []attempt
	if think {
		attempts = append(attempts, attempt{true, config.OllamaThinkingMaxTokens})
	}
	attempts = append(attempts, attempt{false, config.AnalysisMaxTokens})
	var lastErr error
	for _, at := range attempts {
		seed := config.AnalysisSeed
		r, err := u.LLM.Generate(u.Ctx, &llm.Request{Role: llm.RoleAnalysis, EditorialPost: true, Prompt: prompt, Images: encoded, Schema: u.contentAnalysisSchemaForTopic(query, topic),
			MaxTokens: at.tokens, Temperature: 0, Seed: &seed, Think: at.think, UserID: u.ID, Topic: topic, Private: private,
			OnThinking: u.thinkingLogger()})
		if err == nil {
			a := llm.DecodeJSON(r.Text)
			if u.validEditorialVerdict(a) && (!u.openProfilesEnabled() || validPreparedFormatVerdict(topic, a)) && (query == "" || validModelPercent(a["query_match"])) {
				result := u.finishAnalysis(a, topic, query, video != nil || PostItemHasVideo(item), encoded[0], private, r.Model)
				tagCaption := caption
				if text := PostCaptionForAI(item); text != "" {
					tagCaption = text
				}
				if !PostItemHasVideo(item) {
					u.applyContentClassification(result, jx.Str(result, "description"), tagCaption, private)
				}
				return result, nil
			}
			err = errors.New("Модель вернула некорректный JSON-анализ.")
		}
		lastErr = err
		if at.think {
			u.Log("[ИИ мысли] Ответ после размышлений не получен (%s), повторяю без размышлений.", err)
		}
	}
	return nil, lastErr
}

// Keep complete model descriptions; the suggested prompt length is not a
// storage limit and must never cut a sentence in the middle of a word.
func analysisDescription(result jx.M) string {
	return strings.TrimSpace(llm.StripCJK(jx.Str(result, "description")))
}

// Evidence remains a short verbatim excerpt for matching/quality gates.
// The visible "why" is a separate model explanation, not an 80-rune quote.
func analysisExplanation(result jx.M, fallbackEvidence string) string {
	if explanation := strings.TrimSpace(llm.StripCJK(jx.Str(result, "explanation"))); explanation != "" {
		return explanation
	}
	// Old providers and cached responses may not return the new optional
	// field. Label the fallback honestly rather than posing it as reasoning.
	if fallbackEvidence != "" {
		return "Фрагмент публикации: «" + fallbackEvidence + "»"
	}
	return ""
}

func (u *U) finishAnalysis(a jx.M, topic, query string, isVideo bool, firstImage []byte, private bool, model string) Analysis {
	if u.openProfilesEnabled() {
		query = ""
	}
	format := jx.Str(a, "format")
	if !config.IsContentFormat(format) {
		format = "photo"
		if isVideo {
			format = "video"
		}
	}
	evidence := trimRunes(strings.TrimSpace(llm.StripCJK(jx.Str(a, "evidence"))), config.AnalysisEvidenceMax)
	rel := llm.ClampScore(jx.Float(a, "relevance"))
	if a["topic_match"] == false || a["prepared_format"] == noPreparedFormat {
		rel = min(rel, 30)
	}
	if evidence == "" { // жёсткое правило: без цитаты оценка не выше QualityNoEvidenceCap
		rel = min(rel, config.QualityNoEvidenceCap)
	}
	if query != "" {
		rel = min(rel, llm.ClampScore(jx.Float(a, "query_match")))
	}
	humor := u.TopicIsHumor(topic)
	if humor {
		rel = memeRelevanceCap(rel, jx.Str(a, "meme_kind"), jx.Str(a, "joke"))
	}
	// Related topics overlap. The full analysis judges the requested topic using
	// the caption and all available video frames; a forced single-label choice
	// on one image cannot safely override that judgment. Only legacy image
	// responses without a meme verdict need the fallback joke check.
	if humor && jx.Str(a, "meme_kind") == "" && !isVideo && !u.hasSpecificTopic(topic) && !u.JokePresent(firstImage, private) {
		rel = min(rel, config.JokeNoCap)
	}
	return jx.M{"description": analysisDescription(a), "why_relevant": analysisExplanation(a, evidence), "format": format,
		"tags": u.contentAnalysisTags(topic, a["tags"], a["safety"]), "quote": a["quote"] == true, "entity": ContentEntityClean(a["entity"]), "geo": GeoFromAnalysis(a), "evidence": evidence, "joke": trimRunes(llm.StripCJK(jx.Str(a, "joke")), config.AnalysisEvidenceMax), "meme_kind": jx.Str(a, "meme_kind"), "relevance": rel, "prepared_format": a["prepared_format"], "model_relevance": a["relevance"], "topic_match": a["topic_match"], "rating": nil,
		"ukraine": a["ukraine"] == true, "advertising": a["advertising"], "subtopic": nil, "subtopic_p": nil, "model": model, "interest": a["interest"], "practical_value": a["practical_value"], "specificity": a["specificity"]}
}

// memeRelevanceCap makes the model's meme classification enforceable: a known
// template is not automatically a finished joke.
func memeRelevanceCap(relevance int, kind, joke string) int {
	switch kind {
	case "template_or_reaction", "not_meme":
		return min(relevance, config.MemeTemplateCap)
	case "finished_meme", "funny_situation":
		if strings.TrimSpace(joke) == "" {
			return min(relevance, config.JokeNoCap)
		}
	}
	return relevance
}

// thinkingLogger — размышления в журнал кусками ~220 символов.
func (u *U) thinkingLogger() func(string) {
	var buf []rune
	started := false
	return func(chunk string) {
		buf = append(buf, []rune(chunk)...)
		for len(buf) >= 220 {
			cut := 220
			for i := min(260, len(buf)) - 1; i >= 110; i-- {
				if buf[i] == ' ' {
					cut = i
					break
				}
			}
			dir := "мысли"
			if started {
				dir = "мысли+"
			}
			u.Log("[ИИ %s] %s", dir, strings.TrimSpace(string(buf[:cut])))
			buf, started = buf[cut:], true
		}
	}
}

// AnalyzeImageLocal runs the collector's image checks without persisting a candidate.
func (u *U) AnalyzeImageLocal(data []byte, h History, topic string) (jx.M, error) {
	if err := imgx.Validate(data); err != nil {
		return nil, Bad("%s", err.Error())
	}
	item := jx.M{}
	q := u.ParallelQuickScores([]prescreenRow{{Item: item, Poster: data}})[0]
	result := jx.M{"topic": topic, "prescreen_score": q.Score, "prescreen_error": q.Error,
		"prescreen_model": u.LLM.ModelFor(u.Ctx, "prescreen"), "prescreen_threshold": u.prescreenThreshold(item)}
	if u.prescreenIsJunk(q.Score, item) {
		result["accepted"], result["reason"] = false, "быстрая проверка: мусор"
		return result, nil
	}
	a, caption, err := u.analyzeCandidateVision([][]byte{data}, item, h, topic, nil)
	if err != nil {
		return nil, err
	}
	reason := u.admissionReason(a, item, topic, caption)
	result["accepted"], result["reason"] = reason == "", reason
	result["analysis"] = a
	result["tags_info"] = u.ContentTagsPublic(a["tags"])
	return result, nil
}
