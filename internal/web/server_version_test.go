package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPublicServerVersion(t *testing.T) {
	h := publicServerVersion("069f80bb47c34023fd37503e2b286f8153f2fc74")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "https://posta.rocks/server-version", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"revision":"069f80b"`) ||
		strings.Contains(w.Body.String(), "b47c34023") || w.Header().Get("Set-Cookie") != "" ||
		w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Header().Get("X-Robots-Tag"), "noindex") {
		t.Fatalf("unexpected public version response: %d %s %v", w.Code, w.Body.String(), w.Header())
	}
	w = httptest.NewRecorder()
	publicServerVersion("").ServeHTTP(w, httptest.NewRequest("GET", "/server-version", nil))
	if !strings.Contains(w.Body.String(), `"revision":""`) {
		t.Fatalf("unknown revision: %s", w.Body.String())
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/server-version", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("unexpected method status: %d", w.Code)
	}
}
