package posta

import (
	"testing"
	"time"

	"posta/internal/jx"
)

func TestAutopilotBackendRegistry(t *testing.T) {
	names, settings := map[string]bool{}, map[string]bool{}
	for _, backend := range autopilotSearchRegistry {
		if backend.name == "" || backend.setting == "" || backend.search == nil ||
			names[backend.name] || settings[backend.setting] || tunableByKey(backend.setting) == nil {
			t.Fatalf("invalid or duplicate backend: %s (%s)", backend.name, backend.setting)
		}
		names[backend.name], settings[backend.setting] = true, true
	}
	seen := map[string]bool{}
	status := autopilotBackendStatus(func(key string) bool { return key == "search_rutube" })
	for _, row := range status {
		seen[jx.Str(row, "name")] = jx.Bool(row, "enabled")
	}
	if len(status) != len(names) || !seen["Rutube"] || seen["YouTube"] {
		t.Fatalf("incorrect public backend status: %v", status)
	}
}

func TestAutopilotPikabuDirectoryValidatesSearchAndPublicFlags(t *testing.T) {
	const query = "кот"
	body := `<script data-entry="search">{"found":{"communities":[
		{"name":"Cats","link":"cat_digest","is_locked":false,"is_nsfw":false},
		{"name":"Duplicate","link":"cat_digest","is_locked":false,"is_nsfw":false},
		{"name":"Locked","link":"locked","is_locked":true,"is_nsfw":false},
		{"name":"Unknown","link":"unknown"},
		{"name":"Adult","link":"adult","is_locked":false,"is_nsfw":true}
	]}}</script>`
	calls := 0
	found, err := autopilotFindPikabuWith(query, func(raw string, _ int64, _ time.Duration, _ string) FetchResultURL {
		calls++
		return FetchResultURL{URL: raw, FetchResult: FetchResult{OK: true, Status: 200, Bytes: []byte(body)}}
	})
	if err != nil || calls != 1 || len(found) != 1 || found[0].ID != "https://pikabu.ru/community/cat_digest" {
		t.Fatalf("found=%v calls=%d err=%v", found, calls, err)
	}
	for _, tc := range []struct{ final, body string }{
		{"https://pikabu.ru/search?q=wrong", body},
		{"https://pikabu.ru/", body},
		{"https://pikabu.ru/search?q=%D0%BA%D0%BE%D1%82", "<html>access challenge</html>"},
	} {
		got, err := autopilotFindPikabuWith(query, func(string, int64, time.Duration, string) FetchResultURL {
			return FetchResultURL{URL: tc.final, FetchResult: FetchResult{OK: true, Status: 200, Bytes: []byte(tc.body)}}
		})
		if err == nil || len(got) != 0 {
			t.Fatalf("invalid search accepted: %s %v", tc.final, got)
		}
	}
	enabled := false
	for _, backend := range autopilotSearchRegistry {
		if backend.setting == "search_pikabu" {
			enabled = true
		}
	}
	if !enabled {
		t.Fatal("native Pikabu directory not registered")
	}
}
