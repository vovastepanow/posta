package posta

import (
	"fmt"
	"math"
	"strings"

	"posta/internal/config"
	"posta/internal/jx"
)

// ---- Активность: свежесть постов, частота, заморозка ----

func IsPostOutdated(postedAt, at int64, maxDays int) bool {
	if at == 0 {
		at = now()
	}
	return postedAt > 0 && at-postedAt > int64(maxDays)*config.DaySeconds
}

// SourceActivity — последний пост и постов в неделю; nil — дат нет.
func SourceActivity(times []int64, at int64) jx.M {
	if at == 0 {
		at = now()
	}
	var ok []int64
	for _, t := range times {
		if t > 0 && t <= at+config.DaySeconds {
			ok = append(ok, t)
		}
	}
	if len(ok) == 0 {
		return nil
	}
	mn, mx := ok[0], ok[0]
	for _, t := range ok {
		mn, mx = min(mn, t), max(mx, t)
	}
	perWeek := math.Round(float64(len(ok))/math.Max(1, float64(at-mn)/config.DaySeconds)*7*10) / 10
	return jx.M{"last_post": mx, "per_week": perWeek, "checked_at": at}
}

func SourceInactivityReason(activity jx.M, at int64) string {
	if at == 0 {
		at = now()
	}
	if activity == nil {
		return "нет постов с датой"
	}
	days := (at - jx.Int(activity, "last_post")) / config.DaySeconds
	if days > config.SourceStaleDays {
		return fmt.Sprintf("последний пост %d дн назад", days)
	}
	if pw := jx.Float(activity, "per_week"); pw < config.SourceMinPostsPerWeek {
		return fmt.Sprintf("редко публикует: %s постов в неделю", trimFloat(pw))
	}
	return ""
}

func DescribeSourceActivity(activity jx.M) string {
	if activity == nil {
		return "дат постов нет"
	}
	h := (now() - jx.Int(activity, "last_post")) / 3600
	when := "меньше часа назад"
	if h >= 1 && h < 48 {
		when = fmt.Sprintf("%d ч назад", h)
	} else if h >= 48 {
		when = fmt.Sprintf("%d дн назад", h/24)
	}
	return "последний пост " + when + ", ~" + trimFloat(jx.Float(activity, "per_week")) + " в неделю"
}

func IsSourceFrozen(e jx.M, at int64) bool {
	if at == 0 {
		at = now()
	}
	return jx.Int(e, "frozen_until") > at
}

// ApplySourceActivity — заморозить неактивный / разморозить оживший: (запись, frozen|still_frozen|revived|"").
func ApplySourceActivity(entry jx.M, activity jx.M, at int64, extraReason string) (jx.M, string) {
	if at == 0 {
		at = now()
	}
	e := jx.Copy(entry)
	_, was := e["frozen_until"]
	if activity != nil {
		e["activity"] = activity
	}
	reason := extraReason
	if reason == "" {
		reason = SourceInactivityReason(activity, at)
	}
	if reason != "" {
		e["frozen_until"] = at + config.SourceFrozenRecheckDays*config.DaySeconds
		e["frozen_reason"] = reason
		if was {
			return e, "still_frozen"
		}
		return e, "frozen"
	}
	delete(e, "frozen_until")
	delete(e, "frozen_reason")
	if was {
		return e, "revived"
	}
	return e, ""
}

// ---- Качество: аудитория и доля просмотров ----

func qualityCurve(x float64, pts [][2]float64) float64 {
	if x <= pts[0][0] {
		return pts[0][1]
	}
	for i := 1; i < len(pts); i++ {
		if x <= pts[i][0] {
			return pts[i-1][1] + (pts[i][1]-pts[i-1][1])*(x-pts[i-1][0])/(pts[i][0]-pts[i-1][0])
		}
	}
	return pts[len(pts)-1][1]
}

func SourceAudienceScore(subs int64) *float64 {
	if subs <= 0 {
		return nil
	}
	v := math.Round(qualityCurve(math.Log10(float64(subs)), [][2]float64{{2.5, 0}, {3.0, 30}, {4.0, 65}, {5.0, 90}, {6.0, 100}})*10) / 10
	return &v
}

// SourceViewRate — медиана просмотров свежих постов ÷ подписчики (два самых новых пропускаются).
func SourceViewRate(subs int64, views []*int64) *float64 {
	var v []float64
	for _, x := range views {
		if x != nil && *x >= 0 {
			v = append(v, float64(*x))
		}
	}
	if subs < config.SourceMinSubscribersForRate {
		return nil
	}
	if len(v) >= 7 {
		v = v[2:]
	}
	if len(v) > 12 {
		v = v[:12]
	}
	if len(v) < 4 {
		return nil
	}
	r := math.Round(*Median(v)/float64(subs)*10000) / 10000
	return &r
}

func SourceViewRateScore(rate *float64, subs int64) *float64 {
	if rate == nil {
		return nil
	}
	scale := 1.0
	if subs >= 100000 {
		scale = 0.6
	}
	pts := [][2]float64{{0.015 * scale, 0}, {0.05 * scale, 20}, {0.10 * scale, 45}, {0.25 * scale, 80}, {0.45 * scale, 100}}
	v := math.Round(qualityCurve(*rate, pts)*10) / 10
	return &v
}

func SourceDeadAudienceReason(subs int64, rate *float64) string {
	if rate == nil || *rate >= config.SourceDeadViewRate {
		return ""
	}
	return fmt.Sprintf("мёртвая аудитория: посты видят %.1f%% из %s подписчиков", *rate*100, FormatSubscribers(subs))
}

// SourceQualityScore — итог: по теме + аудитория + доля просмотров (неизвестное не штрафует).
func SourceQualityScore(content float64, subs int64, rate *float64) jx.M {
	aud := SourceAudienceScore(subs)
	rs := SourceViewRateScore(rate, subs)
	weighted, weight := content*config.SourceWeightContent, config.SourceWeightContent
	if aud != nil {
		weighted += *aud * config.SourceWeightAudience
		weight += config.SourceWeightAudience
	}
	if rs != nil {
		weighted += *rs * config.SourceWeightViewRate
		weight += config.SourceWeightViewRate
	}
	score := weighted / weight
	if content < config.SourceMinContentScore {
		score = math.Min(content, config.SourceSuggestScore-1)
	}
	out := jx.M{"score": int(math.Round(score)), "content": int(math.Round(content)), "audience": nil, "view_rate_score": nil}
	if aud != nil {
		out["audience"] = *aud
	}
	if rs != nil {
		out["view_rate_score"] = *rs
	}
	return out
}

func DescribeSourceAudience(subs int64, rate *float64, q jx.M) string {
	var parts []string
	if subs > 0 {
		p := FormatSubscribers(subs) + " подписчиков"
		if jx.Has(q, "audience") {
			p += fmt.Sprintf(" (оценка %d)", int(math.Round(jx.Float(q, "audience"))))
		}
		parts = append(parts, p)
	}
	if rate != nil {
		p := fmt.Sprintf("просмотры %d%% подписчиков", int(math.Round(*rate*100)))
		if jx.Has(q, "view_rate_score") {
			p += fmt.Sprintf(" (оценка %d)", int(math.Round(jx.Float(q, "view_rate_score"))))
		}
		parts = append(parts, p)
	}
	if len(parts) == 0 {
		return "аудитория неизвестна"
	}
	return strings.Join(parts, ", ")
}
