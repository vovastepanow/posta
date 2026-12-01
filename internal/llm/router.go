package llm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Call — журнал вызова: для журнала сборщика, ClickHouse и дневного бюджета.
type Call struct {
	Role     Role
	Target   Target
	Req      *Request
	Resp     *Response
	Err      error
	Fallback bool
	Started  time.Time
}

type Router struct {
	Ollama     *Ollama
	OpenRouter *OpenRouter
	// LoadSettings — актуальные настройки (кэширует вызывающий); nil — пресет local.
	LoadSettings func() Settings
	// Spent — потрачено в OpenRouter за сегодня (долл.), с учётом этого процесса; nil — бюджет не проверяется.
	Spent func() float64
	// ReserveFree persists the attempt before sending it to the provider.
	// It returns the authoritative UTC daily count, or denies the attempt.
	ReserveFree func(context.Context, string, int) (int, error)
	// OnCall — после каждого вызова (журнал, ClickHouse, учёт расходов).
	OnCall func(Call)
	// Log — строки в журнал сборщика или ответа API.
	Log func(userID, line string)

	classificationSlots   chan struct{}
	paidOnce              sync.Once
	paidSlots             chan struct{}
	mu                    sync.Mutex
	freeDay               string
	freeUsed              int
	freeDailyBlockedUntil time.Time
	freeBlocked           map[string]time.Time // бесплатная модель → до какого времени её не трогаем (429 от поставщика)
	timeouts              map[Role]int
	slowTill              map[Role]time.Time
	fast                  string
}

func NewRouter(ol *Ollama, or *OpenRouter) *Router {
	r := &Router{classificationSlots: make(chan struct{}, 1), Ollama: ol, OpenRouter: or, timeouts: map[Role]int{}, slowTill: map[Role]time.Time{}}
	ol.ProjectModels = r.projectModels
	return r
}

func (r *Router) Settings() Settings {
	if r.LoadSettings == nil {
		return Preset("free")
	}
	return r.LoadSettings().Normalize()
}

// projectModels — все модели Ollama из настроек (их можно выгружать друг ради друга).
func (r *Router) projectModels() []string {
	s := r.Settings()
	var out []string
	for _, rc := range s.Roles {
		for _, t := range []Target{rc.Primary, rc.Fallback} {
			if t.Provider == "ollama" && t.Model != "" {
				out = append(out, t.Model)
			}
		}
	}
	return append(out, LocalFastCandidates...)
}

// localFast — модель быстрой оценки Ollama: из настроек, если установлена, иначе первая установленная из кандидатов.
func (r *Router) localFast(ctx context.Context, want string) string {
	r.mu.Lock()
	cached := r.fast
	r.mu.Unlock()
	if cached != "" && (want == "" || cached == want) {
		return cached
	}
	pick := want
	if want == "" || !r.Ollama.HasModel(ctx, want) {
		pick = ""
		for _, c := range LocalFastCandidates {
			if r.Ollama.HasModel(ctx, c) {
				pick = c
				break
			}
		}
	}
	if pick == "" {
		pick = want
	}
	r.mu.Lock()
	r.fast = pick
	r.mu.Unlock()
	return pick
}

// Resolve — куда пойдёт задача роли сейчас: с учётом «только быстрой» и временного перехода на резерв.
// Деньги и бесплатная квота проверяются в Generate для каждой цели.
func (r *Router) Resolve(ctx context.Context, role Role) (primary, fallback Target, note string) {
	return r.resolve(ctx, role, r.Settings())
}

func (r *Router) resolve(ctx context.Context, role Role, s Settings) (primary, fallback Target, note string) {
	rc := s.Roles[role]
	primary, fallback = rc.Primary, rc.Fallback
	if primary.Provider == "ollama" && role == RolePrescreen {
		primary.Model = r.localFast(ctx, primary.Model)
	}
	// «Только быстрая модель»: vision-задачи и умные — на модель быстрой оценки, если основная локальная
	if s.FastOnly && role != RolePrescreen && role != RoleEmbed && primary.Provider == "ollama" {
		fast := s.Roles[RolePrescreen].Primary
		if fast.Provider == "ollama" {
			fast.Model = r.localFast(ctx, fast.Model)
		}
		primary, note = fast, "режим «только быстрая модель»"
	}
	r.mu.Lock()
	till := r.slowTill[role]
	r.mu.Unlock()
	if time.Now().Before(till) && !fallback.Empty() {
		primary, fallback, note = fallback, Off, "основная модель не укладывалась во время, до "+till.Format("15:04")+" — резерв"
	}
	return primary, fallback, note
}

func (r *Router) provider(t Target) (Provider, error) {
	switch t.Provider {
	case "ollama":
		return r.Ollama, nil
	case "openrouter":
		if !r.OpenRouter.Configured() {
			return nil, errors.New("OpenRouter не настроен: добавьте OPENROUTER_API_KEY в posta.env")
		}
		return r.OpenRouter, nil
	}
	return nil, fmt.Errorf("модель для этой задачи выключена")
}

// Generate — запрос к модели роли; нельзя или не вышло — к резервной; 18+ и пустые цели — к локальной быстрой.
func (r *Router) Generate(ctx context.Context, req *Request) (*Response, error) {
	s := r.Settings()
	paidPost := req.EditorialPost && !req.Private && s.PaidPostAnalysis && s.DailyBudgetUSD > 0 && s.Roles[req.Role].Primary == FreeVision
	freeOnly, _ := ctx.Value(freeOnlyContextKey{}).(bool)
	freeDiscovery, _ := ctx.Value(freeDiscoveryKey{}).(bool)
	if (freeOnly || (freeDiscovery && !paidPost)) && !req.FreeOnly {
		copy := *req
		copy.FreeOnly = true
		req = &copy
	}
	// Classification sweeps must not burst into a shared free-provider pool.
	if (req.Role == RoleClassify || req.Role == RoleClassifyVerify) && r.classificationSlots != nil {
		select {
		case r.classificationSlots <- struct{}{}:
			defer func() { <-r.classificationSlots }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	primary, fallback, note := r.resolve(ctx, req.Role, s)
	if paidPost && !req.FreeOnly {
		primary, fallback, note = PaidVision, FreeVision, ""
	}
	logf := func(line string) {
		if !req.Quiet && r.Log != nil {
			r.Log(req.UserID, line)
		}
	}
	if note != "" {
		logf("-> Модели: " + note + ".")
	}
	cands := []Target{primary, fallback}
	if req.Private && primary.Provider != "ollama" && fallback.Provider != "ollama" {
		// приватное, а локальной модели у роли нет — модель анализа или быстрой оценки, если она локальная
		for _, role := range []Role{RoleAnalysis, RolePrescreen} {
			if t := s.Roles[role].Primary; t.Provider == "ollama" {
				cands = append(cands, t)
				break
			}
			if t := s.Roles[role].Fallback; t.Provider == "ollama" {
				cands = append(cands, t)
				break
			}
		}
	}
	var lastErr error
	forbiddenOpenRouter := false
	freeRateLimited := false
	nemotronFreeSelected := false
	for _, candidate := range cands {
		if candidate.Provider == "openrouter" && candidate.Model == "nvidia/nemotron-3.5-super-vl:free" {
			nemotronFreeSelected = true
		}
	}
	for i, t := range cands {
		if why := r.blocked(t, req, s); why != "" {
			if t.Provider == "openrouter" && t.Free() && (strings.Contains(why, "429") || strings.Contains(why, "суточного лимита")) {
				freeRateLimited = true
			}
			if !t.Empty() {
				logf(fmt.Sprintf("-> %s пропущена: %s.", t, why))
			}
			if lastErr == nil {
				lastErr = errors.New("нет доступной модели: " + why)
			}
			continue
		}
		if i > 0 && lastErr != nil && !strings.HasPrefix(lastErr.Error(), "нет доступной модели") {
			logf(fmt.Sprintf("-> пробую резерв %s.", t))
		}
		resp, err := r.try(ctx, req, t, i > 0)
		if err == nil {
			if i == 0 {
				r.noteSuccess(req.Role)
			}
			return resp, nil
		}
		if i == 0 {
			r.noteFailure(req.Role, err, primary, fallback)
		}
		lastErr = err
		if t.Provider == "openrouter" && err != nil && strings.Contains(err.Error(), "HTTP 403") {
			forbiddenOpenRouter = true
		}
		if t.Provider == "openrouter" && t.Free() && err != nil &&
			!strings.Contains(err.Error(), "HTTP 401") &&
			(strings.Contains(err.Error(), "429") || strings.Contains(err.Error(), "HTTP 403") ||
				strings.Contains(strings.ToLower(err.Error()), "rate limit") || strings.Contains(err.Error(), "free-models-per-day")) {
			// Free-model access may fail with HTTP 403 as well as 429.
			// The paid reserve remains scoped to the public autopilot, the
			// selected free Nemotron, and the independently enforced spend gate.
			freeRateLimited = true
		}
		if ctx.Err() != nil {
			break
		}
	}
	// Some account/model-specific 403s do not affect the free router. This
	// attempt costs $0 and goes through the same per-attempt call gate,
	// budget ledger and structured-output validation as the selected model.
	// No paid fallback or automatic approval is authorized by this path.
	if allow, _ := ctx.Value(autopilotFreeFallbackKey{}).(bool); allow && forbiddenOpenRouter && !req.Private && ctx.Err() == nil {
		free := Target{Provider: "openrouter", Model: "openrouter/free"}
		alreadyTried := false
		for _, candidate := range cands {
			if candidate == free {
				alreadyTried = true
				break
			}
		}
		if !alreadyTried && r.OpenRouter != nil && r.OpenRouter.Configured() && r.blocked(free, req, s) == "" {
			logf("-> выбранная модель вернула 403; пробую бесплатный резерв OpenRouter.")
			resp, err := r.try(ctx, req, free, true)
			if err == nil {
				return resp, nil
			}
			lastErr = err
		}
	}
	// Use the SAME multimodal Nemotron on its paid endpoint after the free
	// variant is rate-limited. Never use it for ordinary tasks, private requests,
	// FreeOnly requests, or when the scoped database spend gate is exhausted.
	if allow, _ := ctx.Value(autopilotPaidNemotronFallbackKey{}).(bool); allow && primary != PaidVision && hasCallGate(ctx) && freeRateLimited && nemotronFreeSelected && !req.Private && !req.FreeOnly && ctx.Err() == nil &&
		r.OpenRouter != nil && r.OpenRouter.Configured() {
		paid := Target{Provider: "openrouter", Model: "nvidia/nemotron-3.5-super-vl"}
		logf("-> бесплатный Nemotron ограничен; пробую платную версию в пределах бюджета автопилота.")
		if resp, err := r.tryWithPaidReserve(ctx, req, paid, true, true); err == nil {
			return resp, nil
		} else {
			lastErr = err
		}
	}
	if lastErr == nil {
		lastErr = errors.New("модель для этой задачи выключена")
	}
	return nil, lastErr
}

func shortErr(err error) string {
	s := err.Error()
	if len([]rune(s)) > 160 {
		s = string([]rune(s)[:160]) + "…"
	}
	return s
}

func (r *Router) try(ctx context.Context, req *Request, t Target, isFallback bool) (*Response, error) {
	return r.tryWithPaidReserve(ctx, req, t, isFallback, false)
}

func hasCallGate(ctx context.Context) bool {
	gate, ok := ctx.Value(callGateKey{}).(func(context.Context, Target) error)
	return ok && gate != nil
}

// Serialize paid calls per router. Recheck spend after waiting, and keep the
// slot until the provider's cost has been recorded. This limits overshoot to
// one in-flight charge per process; an exact prepaid cap still needs the
// provider's own spending limit, because failed calls can have unknown cost.
func (r *Router) tryWithPaidReserve(ctx context.Context, req *Request, t Target, isFallback, scopedReserve bool) (*Response, error) {
	if t.Provider == "openrouter" && !t.Free() {
		r.paidOnce.Do(func() { r.paidSlots = make(chan struct{}, 1) })
		select {
		case r.paidSlots <- struct{}{}:
			defer func() { <-r.paidSlots }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if scopedReserve {
			if settings := r.Settings(); settings.DailyBudgetUSD > 0 && r.Spent != nil && r.Spent() >= settings.DailyBudgetUSD {
				return nil, errors.New("дневной бюджет платных моделей исчерпан")
			}
			if !hasCallGate(ctx) || req.Private || req.FreeOnly {
				return nil, errors.New("платный резерв требует проверки отдельного бюджета")
			}
		} else if why := r.blocked(t, req, r.Settings()); why != "" {
			return nil, errors.New(why)
		}
	}
	p, err := r.provider(t)
	if err != nil {
		return nil, err
	}
	// Both configured and scoped paid attempts must honor a caller's
	// classification budget. Reserve inside the serialized provider boundary
	// so blocked or unconfigured targets never reserve classification funds.
	var settle func(float64)
	if !t.Free() && req.ReservePaid != nil {
		var ok bool
		settle, ok = req.ReservePaid()
		if !ok {
			return nil, errors.New("исчерпан бюджет классификации")
		}
	}
	if err := checkCallGate(ctx, t); err != nil {
		return nil, err
	}
	if err := r.reserveFreeAttempt(ctx, t, r.Settings().FreeDailyLimit); err != nil {
		return nil, err
	}
	call := Call{Role: req.Role, Target: t, Req: req, Fallback: isFallback, Started: time.Now()}
	if !req.Quiet && r.Log != nil {
		r.Log(req.UserID, exchangeLine("→", t.Model, requestSummary(req, t)))
	}
	resp, err := p.Generate(ctx, t.Model, req)
	r.countFree(t, err)
	if err == nil && strings.TrimSpace(resp.Text) == "" && len(resp.Logprobs) == 0 {
		err = errors.New("модель вернула пустой ответ")
	}
	call.Resp, call.Err = resp, err
	// Record spend before delivering the response. This cannot undo a charge
	// already incurred at the provider, but blocks subsequent requests.
	if reportErr := reportCall(ctx, t, resp, err); reportErr != nil && err == nil {
		err = reportErr
		call.Err = err
	}
	if r.OnCall != nil {
		r.OnCall(call)
	}
	if err == nil && settle != nil {
		settle(resp.CostUSD)
	}
	if !req.Quiet && r.Log != nil {
		reply := ""
		if err != nil {
			reply = "ошибка: " + err.Error()
		} else {
			reply = resp.Text
			if resp.CostUSD > 0 {
				reply += fmt.Sprintf(" [$%.5f]", resp.CostUSD)
			}
		}
		r.Log(req.UserID, exchangeLine("←", t.Model, reply))
	}
	return resp, err
}

// AnalysisThreshold — порог «по теме» для модели, которая сейчас делает анализ.
func (r *Router) AnalysisThreshold(ctx context.Context, def int) int {
	s := r.Settings()
	rc := s.Roles[RoleAnalysis]
	p, _, _ := r.resolve(ctx, RoleAnalysis, s)
	if rc.Threshold > 0 && p == rc.Primary && r.blocked(p, &Request{}, s) == "" {
		return rc.Threshold
	}
	return def
}

// ModelFor — какая модель сейчас выполняет роль (для журнала и админки).
func (r *Router) ModelFor(ctx context.Context, role Role) string {
	p, _, _ := r.Resolve(ctx, role)
	return p.Model
}

// Enabled — есть ли модель у роли.
func (r *Router) Enabled(ctx context.Context, role Role) bool {
	p, f, _ := r.Resolve(ctx, role)
	return !p.Empty() || !f.Empty()
}

// ThresholdForModel — порог «по теме» для оценки, которую дала эта модель (кэшированные оценки старой модели — общий порог).
func (r *Router) ThresholdForModel(model string, def int) int {
	rc := r.Settings().Roles[RoleAnalysis]
	if rc.Threshold > 0 && model != "" && (model == rc.Primary.Model || rc.Primary == FreeVision && model == PaidVision.Model) {
		return rc.Threshold
	}
	return def
}
