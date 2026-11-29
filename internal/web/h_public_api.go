package web

import (
	"context"
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"time"

	"posta/internal/jx"
	"posta/internal/llm"
)

// ---- API: пост в подборку по токену ----

var bearerRe = regexp.MustCompile(`(?i)^Bearer\s+(\S+)$`)

func apiAddPost(c *Ctx) func() (any, error) {
	return func() (any, error) {
		if c.R.Method != "POST" {
			return nil, fail(405, "Метод не поддерживается.")
		}
		m := bearerRe.FindStringSubmatch(strings.TrimSpace(c.R.Header.Get("Authorization")))
		uid := ""
		if m != nil {
			uid = c.A.APITokenUser(c.R.Context(), m[1])
		}
		if uid == "" {
			return nil, fail(401, "Неверный токен.")
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(c.R.Context()), time.Minute)
		defer cancel()
		u := c.A.User(ctx, uid, nil)
		if !u.APIRateTake() {
			return nil, fail(429, "Слишком много запросов: не больше 60 в час.")
		}
		var in jx.M
		body, _ := io.ReadAll(io.LimitReader(c.R.Body, 1<<20))
		if json.Unmarshal(body, &in) != nil || in == nil {
			return nil, fail(400, "Тело запроса должно быть JSON-объектом.")
		}
		r, err := u.APIAddPost(in)
		if err != nil {
			return nil, err
		}
		return ok(r), nil
	}
}

func llmRole(s string) llm.Role { return llm.Role(s) }
