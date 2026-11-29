package llm

import (
	"context"
	"fmt"
	"strings"
	"time"
)

func requestSummary(req *Request, target Target) string {
	prefix := ""
	if !req.Think && !(target.Provider == "openrouter" && req.Role == RoleClassify && strings.HasPrefix(target.Model, "baidu/ernie-5.5")) {
		prefix = "[без размышлений] "
	}
	if n := len(req.Images); n > 0 {
		prefix += fmt.Sprintf("[изображений: %d] ", n)
	}
	return prefix + req.Prompt
}

// exchangeLine — строка журнала обмена: «[ИИ → модель] текст» (сайт показывает её в консоли).
func exchangeLine(dir, model, text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if rs := []rune(text); len(rs) > 1500 {
		text = string(rs[:1497]) + "..."
	}
	return "[ИИ " + dir + " " + model + "] " + text
}

func (r *Router) noteSuccess(role Role) {
	r.mu.Lock()
	r.timeouts[role] = 0
	r.mu.Unlock()
}

// noteFailure: MainModelSlowTimeouts таймаутов основной локальной модели подряд — роль на 6 часов уходит в резерв.
func (r *Router) noteFailure(role Role, err error, primary, fallback Target) {
	if primary.Provider != "ollama" || fallback.Empty() || !strings.Contains(err.Error(), "timed out") {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.timeouts[role]++
	if r.timeouts[role] >= 3 {
		r.slowTill[role] = time.Now().Add(6 * time.Hour)
		r.timeouts[role] = 0
		go r.Ollama.Unload(context.Background(), primary.Model)
	}
}
