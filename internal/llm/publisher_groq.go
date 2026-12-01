package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

const PublisherGroqModel = "openai/gpt-oss-120b"

type PublisherRateLimit struct{ RetryAfter time.Duration }

func (*PublisherRateLimit) Error() string { return "Groq publisher check: HTTP 429" }

// Only called for the public prepared-topic judge when the operator supplies
// a free-plan Groq credential. Do not follow redirects with publication text.
func CheckPublicPublisherIntent(ctx context.Context, key, instructions, publications string) (*Response, error) {
	target := Target{Provider: "groq", Model: PublisherGroqModel + ":free"}
	if err := checkCallGate(ctx, target); err != nil {
		return nil, err
	}
	body, err := json.Marshal(map[string]any{
		"model": PublisherGroqModel, "temperature": 0, "max_completion_tokens": 1200, "reasoning_effort": "low",
		"response_format": map[string]string{"type": "json_object"},
		"messages":        []map[string]string{{"role": "system", "content": instructions}, {"role": "user", "content": publications}},
	})
	if err != nil {
		return nil, err
	}
	call, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(call, http.MethodPost, "https://api.groq.com/openai/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusTooManyRequests {
		seconds, _ := strconv.ParseFloat(response.Header.Get("Retry-After"), 64)
		var delay time.Duration
		if seconds > 0 && seconds <= 30 {
			delay = time.Duration(seconds*float64(time.Second)) + 100*time.Millisecond
		}
		return nil, &PublisherRateLimit{RetryAfter: delay}
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Groq publisher check: HTTP %d", response.StatusCode)
	}
	var output struct {
		Choices []struct {
			FinishReason string                   `json:"finish_reason"`
			Message      struct{ Content string } `json:"message"`
		}
	}
	if err = json.NewDecoder(io.LimitReader(response.Body, 128<<10)).Decode(&output); err != nil || len(output.Choices) != 1 || output.Choices[0].FinishReason != "stop" || !json.Valid([]byte(output.Choices[0].Message.Content)) {
		return nil, errors.New("incomplete Groq publisher response")
	}
	return &Response{Text: output.Choices[0].Message.Content, Provider: "groq", Model: PublisherGroqModel}, nil
}
