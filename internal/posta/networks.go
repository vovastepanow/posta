package posta

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"

	"posta/internal/jx"
)

// Автопостинг: реестр площадок, проверки и отправка очереди. Статусы: ready — публикует; beta — публикует,
// подключает пока только владелец; needs_keys — нужен ключ приложения на сервере; manual / unavailable — публикации нет.

type NetField struct {
	Name   string `json:"name"`
	Label  string `json:"label"`
	Secret bool   `json:"secret,omitempty"`
}

type OAuthFlow struct {
	Authorize func(a *App, state, redirect, verifier string) string
	Exchange  func(a *App, ctx context.Context, code, redirect, verifier string) (map[string]string, error)
	Identify  func(a *App, ctx context.Context, secrets map[string]string) (*NetResource, error)
	Refresh   func(a *App, ctx context.Context, secrets map[string]string) (map[string]string, error)
	PKCE      bool
	RefreshWithAccessToken bool
}

// NetResource — подключённый ресурс: ref, название, секреты, meta.
type NetResource struct {
	Ref     string
	Title   string
	Secrets map[string]string
	Meta    jx.M
}

// NetPost — пост очереди для адаптера: текст и файлы (path, kind).
type NetPost struct {
	Text  string
	Media []Prepared
	Poll  jx.M
	Extras jx.M
}

type NetSent struct {
	URL        string
	MessageIDs []string
	Warning string
	CommentID string
}

type Network struct {
	Key       string
	Title     string
	Prefix    string
	Status    string
	Note      string
	TextLimit [2]int // с файлами, без файлов
	MediaMax  int
	Kinds     []string
	MaxBytes  map[string]int64
	Poll      bool
	Docs      string
	Fields    []NetField
	AppKeys   []string
	Connect   func(a *App, ctx context.Context, in map[string]string) (*NetResource, error)
	Publish   func(a *App, ctx context.Context, c *Channel, p NetPost) (*NetSent, error)
	OAuth     *OAuthFlow
}

var (
	networkCatalogOnce sync.Once
	networkCatalog map[string]*Network
)

// networkTemplates builds immutable adapter definitions once. Configuration
// and mutable slices/maps are copied when a caller requests a network.
func networkTemplates() map[string]*Network {
	networkCatalogOnce.Do(func() { networkCatalog = newNetworkCatalog() })
	return networkCatalog
}

func (a *App) network(platform string) *Network {
	template := networkTemplates()[platform]
	if template == nil {
		return nil
	}
	n := *template
	n.Kinds = slices.Clone(n.Kinds)
	n.MaxBytes = maps.Clone(n.MaxBytes)
	n.Fields = slices.Clone(n.Fields)
	n.AppKeys = slices.Clone(n.AppKeys)
	if n.OAuth != nil {
		flow := *n.OAuth
		n.OAuth = &flow
	}
	if len(n.AppKeys) > 0 {
		n.Status = "needs_keys"
		if a.networkKeysPresent(n.AppKeys) {
			n.Status = "beta"
		}
	}
	return &n
}

// Networks — независимые описания адаптеров с текущей конфигурацией.
func (a *App) Networks() map[string]*Network {
	out := make(map[string]*Network, len(networkTemplates()))
	for key := range networkTemplates() {
		out[key] = a.network(key)
	}
	return out
}

func (a *App) NetworkAppKey(name string) string { return strings.TrimSpace(a.Cfg.NetworkKeys[name]) }

func (a *App) networkKeysPresent(names []string) bool {
	for _, n := range names {
		if a.NetworkAppKey(n) == "" {
			return false
		}
	}
	return len(names) > 0
}

// NetworkFor — адаптер публикации для платформы; соцсеть без публикации — понятная ошибка.
func (a *App) NetworkFor(platform string) (*Network, error) {
	n := a.network(platform)
	if n == nil {
		return nil, Bad("Неизвестная соцсеть: %s.", platform)
	}
	if n.Publish == nil {
		return nil, Bad("%s пока не публикует: %s", n.Title, n.Note)
	}
	return n, nil
}
