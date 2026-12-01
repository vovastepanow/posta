package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOllamaChatUsesMessagesAndReadsContent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			t.Errorf("wrong endpoint: %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		messages, _ := body["messages"].([]any)
		if len(messages) != 2 || messages[0].(map[string]any)["role"] != "system" || messages[1].(map[string]any)["content"] != "user intent" {
			t.Errorf("lost chat roles: %#v", body)
		}
		if _, ok := body["prompt"]; ok {
			t.Error("chat unexpectedly used raw prompt")
		}
		if body["format"] == nil {
			t.Error("lost structured-output schema")
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = w.Write([]byte("{\"message\":{\"content\":\"{\\\"ok\\\":true}\"},\"done\":false}\n{\"message\":{\"content\":\"\"},\"done\":true,\"total_duration\":100,\"eval_count\":5}\n"))
	}))
	defer server.Close()
	o := NewOllama(server.URL)
	o.canThink["test"] = false
	result, err := o.GenerateChat(context.Background(), "test", &Request{System: "system intent", Prompt: "user intent", Schema: map[string]any{"type": "object"}})
	if err != nil || result == nil || result.Text != "{\"ok\":true}" || result.CompletionTokens != 5 {
		t.Fatalf("lost native chat response: %#v %v", result, err)
	}
}
