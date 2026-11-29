package posta

import (
	"posta/internal/jx"
)

// publishingInScope is the SmmBox product scope, independent of adapter readiness.
func publishingInScope(key string) bool {
	switch key {
	case "telegram", "vk", "ok", "max", "youtube", "x", "pinterest", "tumblr":
		return true
	default:
		return false
	}
}

// PublishingConnectionAvailable controls new connections, not existing deliveries.
// Keep inactive adapters in Networks for existing resources and future integration work.
func (n *Network) PublishingConnectionAvailable() bool {
	if n == nil || n.Publish == nil || (n.Status != "ready" && n.Status != "beta") {
		return false
	}
	return publishingInScope(n.Key) && (n.Key == "telegram" || n.Connect != nil || n.OAuth != nil)
}

// PublishingConnectionAllowed is the connection capability for a particular user.
func (n *Network) PublishingConnectionAllowed(owner bool) bool {
	return n.PublishingConnectionAvailable() && (n.Status != "beta" || owner)
}

// NetworksPublicFor — реестр с учётом прав пользователя.
func (a *App) NetworksPublicFor(owner bool) jx.M {
	return a.networksPublic(owner, true)
}

// PublishingInScope gates new publication requests, not historical records.
func PublishingInScope(platform string) bool { return publishingInScope(platform) }

// NetworksPublic — реестр для интерфейса.
func (a *App) NetworksPublic() jx.M {
	return a.networksPublic(false, false)
}

func (a *App) networksPublic(owner, scoped bool) jx.M {
	out := jx.M{}
	for k := range networkTemplates() {
		inScope := publishingInScope(k)
		if scoped && !inScope {
			continue
		}
		n := a.network(k)
		available := n.PublishingConnectionAvailable()
		if scoped {
			available = n.PublishingConnectionAllowed(owner)
		}
		out[k] = jx.M{"title": n.Title, "prefix": n.Prefix, "status": n.Status, "note": n.Note, "text_limit": n.TextLimit, "media_max": n.MediaMax,
			"kinds": orStrs(n.Kinds), "max_bytes": n.MaxBytes, "poll": n.Poll, "poll_limits": networkPollLimits(k), "extras":postExtraKinds(k), "fields": n.Fields, "docs": n.Docs, "oauth": n.OAuth != nil,
			"connect_available": available, "publishing_in_scope": inScope}
	}
	return out
}

// ---- Ресурсы для интерфейса ----

func (u *U) NetworksChannelsPublic() []jx.M {
	return u.networkChannelsPublic(false)
}

// Inactive connections are available only for explicit removal, not as editor targets.
func (u *U) InactiveNetworksChannelsPublic() []jx.M {
	return u.networkChannelsPublic(true)
}

func (u *U) networkChannelsPublic(inactive bool) []jx.M {
	out := []jx.M{}
	for _, c := range u.Channels() {
		if c.Platform != "telegram" && publishingInScope(c.Platform) != inactive {
			out = append(out, jx.M{"id": c.ID, "platform": c.Platform, "title": c.ChatTitle, "ref": c.Ref, "screen_name": jx.Str(c.Meta, "screen_name"), "connected_at": c.ConnectedAt, "schedule": ChannelSchedule(c), "style": u.ChannelStylePublic(c), "hashtags": c.Hashtags, "poll_available":u.ChannelPollAvailable(c), "editor_extras":ChannelExtraKinds(c)})
		}
	}
	return out
}

// NetworkSaveResource — дубль (платформа, ref) и лимит тарифа проверяются здесь.
func (u *U) NetworkSaveResource(platform string, n *Network, res *NetResource) error {
	list := u.Channels()
	for _, c := range list {
		if c.Platform == platform && c.Ref == res.Ref {
			return Conflict("%s: этот ресурс уже подключён.", n.Title)
		}
	}
	if u.TBool("billing_enforce") {
		l := u.BillingLimits()
		if len(list) >= int(jx.Int(l, "channels")) {
			return Conflict("На тарифе «%s» можно подключить ресурсов: %d. Больше — в «Тариф и баланс».", jx.Str(l, "title"), jx.Int(l, "channels"))
		}
	}
	title := res.Title
	if title == "" {
		title = n.Title
	}
	_, err := u.ChannelSave(&Channel{Platform: platform, Ref: res.Ref, Secrets: res.Secrets, Meta: res.Meta, ChatTitle: title, Position: -1})
	return err
}
