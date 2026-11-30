package web

import (
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSEOCanonicalSitemap(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "sitemap.xml"))
	if err != nil {
		t.Fatal(err)
	}
	var sitemap struct {
		URLs []struct {
			Loc string `xml:"loc"`
		} `xml:"url"`
	}
	if err := xml.Unmarshal(raw, &sitemap); err != nil || len(sitemap.URLs) < 10 {
		t.Fatalf("invalid sitemap: %v, %d URLs", err, len(sitemap.URLs))
	}
	h := staticSite(root)
	seen := map[string]bool{}
	for _, entry := range sitemap.URLs {
		u, err := url.Parse(entry.Loc)
		if err != nil || u.Scheme != "https" || u.Host != "posta.rocks" || u.RawQuery != "" || u.Fragment != "" || seen[entry.Loc] {
			t.Fatalf("invalid canonical: %s", entry.Loc)
		}
		seen[entry.Loc] = true
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", entry.Loc, nil))
		html := w.Body.String()
		if w.Code != 200 || !strings.Contains(html, `rel="canonical" href="`+entry.Loc+`"`) || !strings.Contains(html, "<h1>") || !strings.Contains(html, `name="description"`) || w.Header().Get("Set-Cookie") != "" || strings.Contains(w.Header().Get("X-Robots-Tag"), "noindex") {
			t.Fatalf("non-indexable sitemap page %s: %d", entry.Loc, w.Code)
		}
	}
	for _, path := range []string{"/guides/missing.html", "/free-tools/missing.html", "/guides/../docs/seo-public.md"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "https://posta.rocks"+path, nil))
		if w.Code != 404 {
			t.Fatalf("unexpected public path %s: %d", path, w.Code)
		}
	}
}

func TestSEOCanonicalHost(t *testing.T) {
	h := canonicalHost(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }), "https://posta.rocks")
	for _, tc := range []struct {
		method, target, location string
		status int
	}{
		{"GET", "https://www.posta.rocks/features/search.html?q=x", "https://posta.rocks/features/search.html?q=x", 301},
		{"HEAD", "https://www.posta.rocks/", "https://posta.rocks/", 301},
		{"GET", "https://posta.rocks/", "", 200},
		{"GET", "http://127.0.0.1:8090/", "", 200},
		{"POST", "https://www.posta.rocks/api", "", 200},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.target, nil))
		if w.Code != tc.status || w.Header().Get("Location") != tc.location {
			t.Fatalf("%s %s: %d %q", tc.method, tc.target, w.Code, w.Header().Get("Location"))
		}
	}
}

func TestSEOLegacyRoutes(t *testing.T) {
	h := staticSite(filepath.Join("..", ".."))
	for canonical, old := range publicPages {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "https://posta.rocks"+old+"?from=test", nil))
		if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != canonical+"?from=test" {
			t.Fatalf("legacy URL %s: %d %q", old, w.Code, w.Header().Get("Location"))
		}
	}
}

func TestSEOTransliteratedRoutes(t *testing.T) {
	h := staticSite(filepath.Join("..", ".."))
	for old, canonical := range legacyPublicSlugs {
		if _, ok := publicPages[canonical]; !ok {
			t.Fatalf("unknown canonical destination %s", canonical)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "https://posta.rocks"+old+"?from=test", nil))
		if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != canonical+"?from=test" {
			t.Fatalf("transliterated URL %s: %d %q", old, w.Code, w.Header().Get("Location"))
		}
	}
}
