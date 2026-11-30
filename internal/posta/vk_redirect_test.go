package posta

import (
	"testing"

	"posta/internal/config"
)

func TestVKOAuthRedirectURIUsesPublicPrefix(t *testing.T) {
	cases := []struct{ base, explicit, want string }{
		{"http://localhost/posta", "", "http://localhost/posta/auth/vk/callback"},
		{"https://example.com/posta/", "", "https://example.com/posta/auth/vk/callback"},
		{"https://example.com/posta", "https://example.com/custom", "https://example.com/custom"},
		{"https://example.com/posta", "https://example.com/posta/index.php?action=vk_oauth_callback", "https://example.com/posta/auth/vk/callback"},
		{"", "", ""},
	}
	for _, tc := range cases {
		a := &App{Cfg: config.Server{PublicURL: tc.base, VKRedirectURI: tc.explicit, VKClientID: "123"}}
		if got := a.VKOAuthRedirectURI(); got != tc.want {
			t.Errorf("base %q explicit %q: got %q, want %q", tc.base, tc.explicit, got, tc.want)
		}
		if a.VKOAuthConfigured() != (tc.want != "") {
			t.Errorf("incorrect configured state for %q", tc.base)
		}
	}
}

func TestPostaProductionVKClientID(t *testing.T) {
	a := &App{Cfg: config.Server{PublicURL: "https://posta.rocks"}}
	if a.VKOAuthClientID() != "54876825" || !a.VKOAuthConfigured() {
		t.Fatal("production VK ID is not configured")
	}
	a.Cfg.VKClientID = "123"
	if a.VKOAuthClientID() != "123" {
		t.Fatal("explicit ID must take precedence")
	}
	a.Cfg.VKClientID = ""
	a.Cfg.PublicURL = "https://example.com"
	if a.VKOAuthClientID() != "" {
		t.Fatal("production ID leaked into self-hosted deployment")
	}
}
