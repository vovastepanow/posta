package web

import (
	"posta/internal/config"
	"posta/internal/jx"
	"posta/internal/posta"
)

// ---- Тариф ----

func billingInfo(c *Ctx) (any, error) {
	u := c.U
	ctx := c.R.Context()
	limits := u.BillingLimits()
	plans := []jx.M{}
	once := u.BillingOnceAvailable()
	for _, p := range config.BillingPlans {
		plans = append(plans, jx.M{"id": p.Key, "title": p.Title, "tag": p.Tag, "price": p.Price, "channels": p.Channels, "posts_per_day": p.PostsPerDay, "schedule": p.Schedule,
			"once": p.Once, "posts_per_hour": posta.BillingHourLimit(p.PostsPerDay), "days": posta.PlanDays(p), "available": !p.Once || once})
	}
	code, _ := u.ReferralCode()
	var refBy string
	c.A.DB.Pool.QueryRow(ctx, `SELECT referred_by FROM users WHERE id = $1`, u.ID).Scan(&refBy)
	ref := jx.Merge(u.ReferralStats(), jx.M{"code": code, "percent": config.ReferralPercent, "bound": refBy != ""})
	cu := config.BillingCustom
	return jx.M{"balance": posta.KopToRub(c.A.BalanceKop(ctx, c.A.DB.Pool, u.ID)), "plan": limits, "enforce": c.A.TBool("billing_enforce"), "period_days": config.BillingPeriodDays,
		"usage": jx.M{"hour": u.BillingPostsSince(now() - 3600), "day": u.BillingPostsSince(now() - 86400)}, "plans": plans,
		"custom": jx.M{"base": cu.Base, "channel": cu.Channel, "posts_step": cu.PostsStep, "posts_step_price": cu.PostsStepPrice, "max_channels": cu.MaxChannels,
			"max_posts_per_day": cu.MaxPostsPerDay, "hour_share": config.BillingHourShare}, "referral": ref, "ledger": u.BillingPublic()["ledger"]}, nil
}
