package llm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// blocked — почему цель сейчас нельзя использовать ("" — можно): приватный запрос, деньги, бесплатная квота.
func (r *Router) blocked(t Target, req *Request, s Settings) string {
	if t.Empty() {
		return "выключено"
	}
	if req.FreeOnly && !t.Free() {
		return "для запроса разрешены только бесплатные модели"
	}
	if t.Provider != "openrouter" {
		return ""
	}
	if req.Private {
		return "18+ — только локальная модель"
	}
	if !t.Free() {
		if s.DailyBudgetUSD <= 0 {
			return "платные модели выключены (бюджет $0)"
		}
		if r.Spent != nil && r.Spent() >= s.DailyBudgetUSD {
			return fmt.Sprintf("дневной бюджет $%.2f исчерпан", s.DailyBudgetUSD)
		}
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if till, ok := r.freeBlocked[t.Model]; ok && time.Now().Before(till) {
		return "у бесплатной модели перегрузка (429) до " + till.Format("15:04")
	}
	if time.Now().Before(r.freeDailyBlockedUntil) {
		return "OpenRouter сообщил об исчерпании суточного лимита; повторная проверка после " + r.freeDailyBlockedUntil.Format("15:04")
	}
	if s.FreeDailyLimit > 0 && r.freeDay == time.Now().UTC().Format("2006-01-02") && r.freeUsed >= s.FreeDailyLimit {
		return "достигнут заданный лимит бесплатных запросов"
	}
	return ""
}

func (r *Router) countFree(t Target, err error) {
	if t.Provider != "openrouter" || !t.Free() {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	if err != nil && strings.Contains(strings.ToLower(err.Error()), "free-models-per-day") {
		// Периодически пробуем снова: время сброса может измениться.
		r.freeDailyBlockedUntil = time.Now().Add(15 * time.Minute)
		return
	}
	if err != nil && (strings.Contains(err.Error(), "429") || strings.Contains(strings.ToLower(err.Error()), "rate limit")) {
		if r.freeBlocked == nil {
			r.freeBlocked = map[string]time.Time{}
		}
		pause := 2 * time.Minute // «в минуту» — короткая пауза; перегрузка поставщика — дольше
		if !strings.Contains(err.Error(), "per-min") && !strings.Contains(err.Error(), "tpm_rate_limit_exceeded") {
			pause = 15 * time.Minute
		}
		r.freeBlocked[t.Model] = time.Now().Add(pause)
	}
}

// reserveFreeAttempt holds the local lock across the durable reservation.
// Failed transport attempts remain counted; a rejected call gate does not
// consume the provider quota. A zero configured limit retains unlimited mode.
func (r *Router) reserveFreeAttempt(ctx context.Context, t Target, limit int) error {
	if t.Provider != "openrouter" || !t.Free() {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	day := time.Now().UTC().Format("2006-01-02")
	if r.freeDay != day {
		r.freeDay, r.freeUsed = day, 0
	}
	if limit > 0 && r.freeUsed >= limit {
		return errors.New("достигнут заданный лимит бесплатных запросов")
	}
	if r.ReserveFree != nil {
		count, err := r.ReserveFree(ctx, day, limit)
		if err != nil {
			return err
		}
		r.freeUsed = count
	} else {
		r.freeUsed++
	}
	return nil
}

// SetFreeUsed — сколько бесплатных запросов уже сделано сегодня (восстановление после перезапуска).
func (r *Router) SetFreeUsed(n int) {
	r.mu.Lock()
	r.freeDay, r.freeUsed = time.Now().UTC().Format("2006-01-02"), n
	r.mu.Unlock()
}

// FreeUsed — бесплатных запросов за сегодня.
func (r *Router) FreeUsed() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.freeDay != time.Now().UTC().Format("2006-01-02") {
		return 0
	}
	return r.freeUsed
}
