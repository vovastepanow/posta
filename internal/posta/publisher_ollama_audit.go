package posta

import (
	"context"
	"errors"
	"fmt"
	"posta/internal/jx"
	"posta/internal/llm"
	"time"
)

func (a *App) generatePublisherIntentCompact(ctx context.Context, intent string, documents []jx.M) (*llm.Response, error) {
	properties := jx.M{}
	required := []string{}
	for _, doc := range documents {
		id := fmt.Sprint(jx.Int(doc, "id"))
		required = append(required, id)
		mask := jx.M{"type": "array", "items": jx.M{"type": "boolean"}, "minItems": len(jx.ToStrs(doc["posts"])), "maxItems": len(jx.ToStrs(doc["posts"]))}
		properties[id] = jx.M{"type": "object", "properties": jx.M{"topic": mask, "query": mask, "uncertain": jx.M{"type": "boolean"}}, "required": []string{"topic", "query", "uncertain"}, "additionalProperties": false}
	}
	schema := jx.M{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
	req := &llm.Request{Role: llm.RoleSmart, Temperature: 0, MaxTokens: 350, Schema: schema, Timeout: 20 * time.Minute, Quiet: true, Prompt: publisherIntentInstructions + "\n" + intent + "\nПубликации: " + string(jx.Marshal(documents)) + `
В ЭТОМ запросе используй компактный формат вместо matching_posts/reason: объект с ключами id авторов.
Для каждого id: topic — массив true/false по публикациям в исходном порядке (соответствие исходной теме); query — такой же массив соответствия теме И поисковому подзапросу; uncertain — недостаточно содержания для решения. query=true допустимо только при topic=true. Никаких пояснений и дополнительных полей.`}
	call, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	o := llm.NewOllama(a.Cfg.OllamaURL)
	o.NumCtx = 8192
	o.KeepAlive = "10m"
	result, err := o.GenerateChat(call, a.publisherAuditOllama, req)
	if err != nil {
		return nil, err
	}
	rows, err := publisherDecodeCompact(llm.DecodeJSON(result.Text), documents)
	if err != nil {
		return nil, err
	}
	result.Text = string(jx.Marshal(jx.M{"sources": rows}))
	return result, nil
}

func publisherDecodeCompact(response jx.M, documents []jx.M) ([]jx.M, error) {
	if len(response) != len(documents) {
		return nil, errors.New("incomplete local publisher response")
	}
	result := []jx.M{}
	for _, doc := range documents {
		key := fmt.Sprint(jx.Int(doc, "id"))
		row := jx.Map(response, key)
		uncertain, ok := row["uncertain"].(bool)
		if !ok {
			return nil, errors.New("invalid local publisher uncertainty")
		}
		topic, ok := row["topic"].([]any)
		if !ok || len(topic) != len(jx.ToStrs(doc["posts"])) {
			return nil, errors.New("invalid local topic mask")
		}
		query, ok := row["query"].([]any)
		if !ok || len(query) != len(topic) {
			return nil, errors.New("invalid local query mask")
		}
		matching, direct := []any{}, []any{}
		for i, t := range topic {
			yes, valid := t.(bool)
			specific, specificValid := query[i].(bool)
			if !valid || !specificValid || (specific && !yes) {
				return nil, errors.New("inconsistent local publisher evidence")
			}
			if yes {
				matching = append(matching, i)
			}
			if specific {
				direct = append(direct, i)
			}
		}
		result = append(result, jx.M{"id": doc["id"], "matching_posts": matching, "direct_matching_posts": direct, "uncertain": uncertain, "reason": "Локальная проверка исходной темы и подзапроса по публикациям"})
	}
	return result, nil
}
