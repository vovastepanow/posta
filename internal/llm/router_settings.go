package llm

import (
	"strings"
)

// Target — где выполнять задачу роли.
type Target struct {
	Provider string `json:"provider"` // ollama | openrouter | off
	Model    string `json:"model"`
}

func (t Target) Empty() bool { return t.Provider == "" || t.Provider == "off" || t.Model == "" }

// Free — бесплатная цель: локальная модель или :free-модель OpenRouter.
func (t Target) Free() bool {
	return t.Provider == "ollama" || strings.HasSuffix(t.Model, ":free") || t.Model == "openrouter/free"
}

func (t Target) String() string {
	if t.Empty() {
		return "выключено"
	}
	return t.Provider + ":" + t.Model
}

type RoleConfig struct {
	ProviderOrder []string `json:"provider_order,omitempty"`
	Primary       Target   `json:"primary"`
	Fallback      Target   `json:"fallback"`
	// Threshold — порог «по теме» для роли analysis под эту модель (0 — общий 80): у моделей разная шкала.
	Threshold int `json:"threshold,omitempty"`
}

// Settings — настройки моделей (kv admin:llm), меняются в админке.
type Settings struct {
	Preset           string              `json:"preset"` // local | cloud | hybrid | custom
	Roles            map[Role]RoleConfig `json:"roles"`
	PaidPostAnalysis bool                `json:"paid_post_analysis"` // use the paid Nemotron endpoint for selected posts
	FastOnly         bool                `json:"fast_only"`          // все задачи vision — на модель быстрой оценки (локальный режим слабой видеокарты)
	DailyBudgetUSD   float64             `json:"daily_budget_usd"`   // платные модели: 0 — не вызываются вовсе; превышен — задача идёт в резерв
	FreeDailyLimit   int                 `json:"free_daily_limit"`   // бесплатных запросов OpenRouter в сутки (у ключа 1000); исчерпаны — резерв
	ThinkInParser    bool                `json:"think_in_parser"`
}

// Модели по умолчанию. Облачные выбраны по замеру на истории оценок (posta ai-bench) — см. docs/MODELS.md.
var (
	LocalFast   = Target{"ollama", "qwen3-vl:2b-instruct"}
	LocalSmart  = Target{"ollama", "qwen3.5-vision:latest"}
	LocalEmbed  = Target{"ollama", "bge-m3"}
	FreeVision  = Target{"openrouter", "nvidia/nemotron-3.5-super-vl:free"}
	PaidVision  = Target{"openrouter", "nvidia/nemotron-3.5-super-vl"}
	CloudFast   = Target{"openrouter", "qwen/qwen3.7-flash"}
	CloudVision = Target{"openrouter", "google/gemini-3.1-flash-lite"}
	CloudJudge  = Target{"openrouter", "qwen/qwen3.8-flash"}
	CloudSmart  = Target{"openrouter", "anthropic/claude-sonnet-5.5"}
	CloudText   = Target{"openrouter", "deepseek/deepseek-v4.1-flash"}
	Off         = Target{"off", ""}

	// Модели быстрой оценки Ollama по порядку: берётся первая установленная.
	LocalFastCandidates = []string{"qwen3-vl:2b-instruct", "qwen3-vl:2b", "qwen2.5vl:3b"}
)

// Preset — готовый набор:
//
//	free   — бесплатная модель OpenRouter, без обязательной локальной модели и повторного быстрого анализа;
//	local  — всё на Ollama;
//	hybrid — отсев локально, остальное — дешёвые платные модели (нужен бюджет);
//	cloud  — запросы в OpenRouter, без локальных моделей.
func Preset(name string) Settings {
	s := Settings{Preset: name, Roles: map[Role]RoleConfig{}, DailyBudgetUSD: 0, FreeDailyLimit: 1000}
	set := func(r Role, p, f Target) { s.Roles[r] = RoleConfig{Primary: p, Fallback: f} }
	set(RoleClassify, Off, Off)
	set(RoleClassifyVerify, Off, Off)
	switch name {
	case "free":
		set(RoleClassify, FreeVision, Off)
		// Avoid buying a second inference for the same post. The collector
		// proceeds to its full analysis when the quick local screen is off.
		set(RolePrescreen, Off, Off)
		s.Roles[RoleAnalysis] = RoleConfig{Primary: FreeVision, Fallback: Off, Threshold: 65}
		set(RoleJudge, FreeVision, Off)
		set(RoleSmart, FreeVision, Off)
		set(RoleText, FreeVision, Off)
		set(RoleRadar, FreeVision, Off)
		set(RoleTranslate, Off, Off)
		set(RoleEmbed, Off, Off)
	case "cloud":
		set(RoleClassify, Target{"openrouter", "nvidia/nemotron-3.5-super-vl"}, Off)
		set(RoleClassifyVerify, CloudSmart, Off)
		s.DailyBudgetUSD = 0.5
		set(RolePrescreen, CloudFast, Off)
		set(RoleAnalysis, CloudVision, Off)
		set(RoleJudge, CloudJudge, Off)
		set(RoleSmart, CloudSmart, Off)
		set(RoleText, CloudText, Off)
		set(RoleRadar, CloudText, Off)
		set(RoleTranslate, CloudText, Off)
		set(RoleEmbed, Off, Off)
	case "hybrid":
		s.DailyBudgetUSD = 0.3
		set(RolePrescreen, LocalFast, CloudFast)
		set(RoleAnalysis, CloudVision, LocalSmart)
		set(RoleJudge, CloudJudge, LocalSmart)
		set(RoleSmart, CloudSmart, LocalSmart)
		set(RoleText, CloudText, LocalSmart)
		set(RoleRadar, CloudText, LocalSmart)
		set(RoleTranslate, Off, Off)
		set(RoleEmbed, LocalEmbed, Off)
	default:
		s.Preset = "local"
		set(RolePrescreen, LocalFast, Off)
		set(RoleAnalysis, LocalSmart, Off)
		set(RoleJudge, LocalSmart, Off)
		set(RoleSmart, LocalSmart, Off)
		set(RoleText, LocalSmart, Off)
		set(RoleRadar, LocalSmart, Off)
		set(RoleTranslate, Off, Off)
		set(RoleEmbed, LocalEmbed, Off)
	}
	return s
}

// Normalize fills missing roles from the free preset, migrating only exact
// legacy defaults. Explicit custom model choices remain unchanged.
func (s Settings) Normalize() Settings {
	base := Preset("free")
	roles := make(map[Role]RoleConfig, len(s.Roles))
	for role, cfg := range s.Roles {
		roles[role] = cfg
	}
	s.Roles = roles
	if s.Preset == "free" {
		for _, role := range []Role{RoleAnalysis, RoleJudge, RoleSmart, RoleText, RoleRadar} {
			cfg := s.Roles[role]
			if cfg.Primary == FreeVision && cfg.Fallback == LocalSmart {
				cfg.Fallback = Off
				s.Roles[role] = cfg
			}
		}
		for role, legacy := range map[Role]Target{RolePrescreen: LocalFast, RoleEmbed: LocalEmbed} {
			cfg := s.Roles[role]
			if cfg.Primary == legacy && cfg.Fallback.Empty() {
				cfg.Primary, cfg.Fallback = Off, Off
				s.Roles[role] = cfg
			}
		}
	}
	for _, r := range Roles {
		if _, ok := s.Roles[r]; !ok {
			s.Roles[r] = base.Roles[r]
		}
	}
	if s.Preset == "" {
		s.Preset = "custom"
	}
	return s
}
