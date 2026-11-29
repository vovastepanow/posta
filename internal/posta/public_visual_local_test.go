package posta

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"posta/internal/config"

	"posta/internal/jx"
)

func TestLocalVisualModelIdentity(t *testing.T) {
	if localVisualModelID("embeddinggemma") != "" || localVisualModelID("/models/0123456789012345678901234567890123456789") != "" {
		t.Fatal("unversioned or relative model accepted")
	}
	if !isLocalVisualModel(localVisualModelID("0123456789012345678901234567890123456789")) ||
		isLocalVisualModel("local:embeddinggemma-2:latest:image-text:512:v1") ||
		isLocalVisualModel("local:embeddinggemma-2:0123456789012345678901234567890123456789:image-text:512:v2") {
		t.Fatal("immutable model snapshot rejected")
	}
}

func TestPublicVisualSingleImage(t *testing.T) {
	post := jx.M{"image":"https://example.org/a.jpg"}
	if !publicVisualSingleImage(post) {
		t.Fatal("standalone public image rejected")
	}
	for _, extra := range []jx.M{
		{"audio_declared":true},
		{"video":"https://example.org/a.mp4"},
		{"media_incomplete":true},
		{"source_sensitive":true},
		{"images":[]any{"https://example.org/a.jpg","https://example.org/b.jpg"}},
		{"image":"https://example.org/a.jpg?token=private"},
	} {
		if publicVisualSingleImage(jx.Merge(post,extra)) {
			t.Fatalf("incomplete or unsupported media accepted: %v",extra)
		}
	}
}

func TestLocalVisualEncoderSocketProtocol(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "model.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	revision := "0123456789012345678901234567890123456789"
	a := &App{Cfg: config.Server{LocalEmbedSocket:path, LocalEmbedRevision:revision}}
	a.startLocalVisualEncoder()
	e := a.localVisual
	if !e.ready() {
		t.Fatal("configured socket not ready")
	}
	calls := make(chan map[string]any,2)
	server := &http.Server{Handler:http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		var body map[string]any
		if r.Method != http.MethodPost || r.URL.Path != "/embed" || json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w,"bad request",400)
			return
		}
		calls <- body
		vector := make([]float64,512)
		vector[0],vector[1] = 3,4
		if body["text"] == "bad vector" {
			vector = vector[:12]
		}
		_ = json.NewEncoder(w).Encode(vector)
	})}
	go server.Serve(listener)
	defer server.Close()
	ctx,cancel := context.WithTimeout(context.Background(),3*time.Second)
	defer cancel()
	got := e.encode(ctx,"image caption",[]byte{1,2,3})
	if len(got)!=512 || got[0]<0.599 || got[0]>0.601 || got[1]<0.799 || got[1]>0.801 {
		t.Fatalf("invalid vector %v",got)
	}
	body := <-calls
	if body["model"] != e.model || body["image"]!="AQID" || body["text"]!="image caption" {
		t.Fatalf("wrong protocol: %v",body)
	}
	if v := e.encode(ctx,"bad vector",nil); v != nil {
		t.Fatal("malformed response accepted")
	}
	<-calls
	e.slot <- struct{}{}
	if v := e.encode(ctx,"busy",nil); v != nil {
		t.Fatal("concurrent inference not bounded")
	}
	<-e.slot
}
