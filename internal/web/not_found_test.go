package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrandedNotFoundPage(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("homepage"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := staticSite(root)
	for _, tc := range []struct {
		method, path, accept string
		status               int
		branded              bool
	}{
		{http.MethodGet, "/missing-page", "text/html", 404, true},
		{http.MethodGet, "/404.html", "text/html", 404, true},
		{http.MethodGet, "/landing/missing.html", "text/html", 404, true},
		{http.MethodGet, "/search", "text/html", 404, true},
		{http.MethodGet, "/css/missing.css", "*/*", 404, false},
		{http.MethodGet, "/api/missing", "application/json", 404, false},
		{http.MethodGet, "/missing-data", "application/json", 404, false},
		{http.MethodGet, "/", "text/html", 200, false},
		{http.MethodHead, "/missing-page", "text/html", 404, true},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, tc.path, nil)
			r.Header.Set("Accept", tc.accept)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("status %d, want %d", w.Code, tc.status)
			}
			if tc.branded {
				if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") ||
					w.Header().Get("Cache-Control") != "no-store" ||
					w.Header().Get("X-Robots-Tag") != "noindex, nofollow" {
					t.Fatal("missing branded error headers")
				}
				if tc.method == http.MethodHead {
					if w.Body.Len() != 0 {
						t.Fatal("HEAD returned body")
					}
				} else if !strings.Contains(w.Body.String(), "Эта страница потерялась") ||
					!strings.Contains(w.Body.String(), "href=\"/\"") {
					t.Fatal("missing branded content")
				}
			} else if strings.Contains(w.Body.String(), "Эта страница потерялась") {
				t.Fatal("unexpected branded response")
			}
		})
	}
}
