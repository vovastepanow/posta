package posta

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"posta/internal/config"
	proxycore "posta/internal/proxy"
)

type environmentTestTransport func(*http.Request) (*http.Response, error)

func (f environmentTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestLocalNetworkNeverUsesConfiguredProxies(t *testing.T) {
	a := &App{Cfg: config.Server{ProxyDirect: true, RUScraperProxy: "http://127.0.0.1:1", GlobalMediaProxy: "http://127.0.0.1:1"}}
	m := newProxyManager(a)
	a.Proxies = m
	for _, role := range []proxycore.Role{proxycore.Scraper, proxycore.Media} {
		pool, err := m.pool(context.Background(), "vk", role)
		if err != nil || len(pool) != 0 {
			t.Fatal("local proxy pool is not empty")
		}
		direct := environmentTestTransport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("direct")), Header: make(http.Header)}, nil
		})
		req, _ := http.NewRequest(http.MethodGet, "https://vk.com/", nil)
		res, err := m.WrapRole(direct, nil, role, "vk", true).RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || string(body) != "direct" {
			t.Fatal("request did not reach direct transport")
		}
	}
	if _, err := m.ScraperClient("vk"); err != nil {
		t.Fatal("strict client must allow local direct mode", err)
	}
	if m.MediaProxyURL("vk") != "" || m.Check(context.Background(), "example") == nil {
		t.Fatal("manual proxy access was not disabled")
	}
}
