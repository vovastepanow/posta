package posta

import "testing"

func TestYtdlpOutputPath(t *testing.T) {
	if got := ytdlpOutputPath("PROG 1 2 NA 1\n /tmp/old.mp4 \nPROG 2 2 NA 1\n\n /tmp/final.mp4\n"); got != "/tmp/final.mp4" {
		t.Fatalf("got %q", got)
	}
	if got := ytdlpOutputPath(" \nPROG 1 2 NA 1\n"); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestSelectVideoJobPreservesPriorityAndTies(t *testing.T) {
	jobs := []VideoJob{
		{UID: "u", Key: "ordinary", Via: "ytdlp", NextAt: 1},
		{UID: "u", Key: "preview:first", Via: "ytdlp", NextAt: 3},
		{UID: "u", Key: "preview:second", Via: "ytdlp", NextAt: 3},
		{UID: "u", Key: "preview:tgu", Via: "tgu", NextAt: 4},
		{UID: "u", Key: "preview:later", Via: "ytdlp", NextAt: 20},
	}
	running := map[string]bool{}
	active := map[string]int{}
	check := func(want string) {
		t.Helper()
		got := selectVideoJob(jobs, 10, running, active)
		if got == nil || got.Key != want {
			t.Fatalf("got %+v, want %s", got, want)
		}
	}
	check("preview:first")
	running[progressKey("u", "preview:first")] = true
	check("preview:second")
	active["ytdlp"] = videoWorkers["ytdlp"]
	check("preview:tgu")
	active["tgu"] = videoWorkers["tgu"]
	if got := selectVideoJob(jobs, 10, running, active); got != nil {
		t.Fatalf("all workers busy: %+v", got)
	}
}
