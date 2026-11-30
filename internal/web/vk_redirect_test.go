package web

import (
	"net/http/httptest"
	"testing"

	"posta/internal/config"
	"posta/internal/posta"
)

func TestVKRedirectPreservesApplicationPrefix(t *testing.T) {
	for _, tc := range []struct{ public, base, result, want string }{
		{"http://localhost/posta", "", "error", "http://localhost/posta/?vk=error#account"},
		{"", "/posta", "misconfigured", "/posta/?vk=misconfigured#account"},
		{"", "", "unexpected", "/?vk=error#account"},
	} {
		w := httptest.NewRecorder()
		c := &Ctx{W: w, R: httptest.NewRequest("GET", "http://backend/index.php", nil), A: &posta.App{Cfg: config.Server{PublicURL: tc.public, BasePath: tc.base}}}
		if _, err := vkRedirect(c, tc.result); err != nil {
			t.Fatal(err)
		}
		if got := w.Header().Get("Location"); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

// The callback path fixes the action server-side: query parameters from the
// provider must not override dispatch, and unsupported methods are rejected.
func TestVKCallbackPathRejectsPost(t *testing.T) {
	s := New(&posta.App{Cfg: config.Server{Root: t.TempDir(), MediaURL: "media", PublicURL: "https://posta.rocks"}})
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "https://posta.rocks/auth/vk/callback?action=auth_status", nil)
	s.Handler().ServeHTTP(w, r)
	if w.Code != 405 || w.Header().Get("Allow") != "GET" {
		t.Fatalf("callback dispatch: %d %s", w.Code, w.Body.String())
	}
}
