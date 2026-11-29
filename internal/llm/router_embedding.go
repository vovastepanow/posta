package llm

import (
	"context"
	"errors"
	"time"
)

// SourceEmbeddingTarget is deliberately independent of the legacy local
// embedding role. Public autopilot never starts Ollama.
func (r *Router) SourceEmbeddingTarget() Target {
	if !r.OpenRouter.Configured() {
		return Off
	}
	return Target{"openrouter", "nvidia/nemotron-3.5-embed-1b:free"}
}

// EmbedSource uses only the bounded OpenRouter route, with no paid fallback.
func (r *Router) EmbedSource(ctx context.Context, target Target, texts []string) ([][]float64, error) {
	return r.embedSource(ctx, target, texts, "search_document")
}

// EmbedSearchQuery encodes a retrieval query in the model's query mode.
// Keep document vectors unchanged and never silently use a paid model.
func (r *Router) EmbedSearchQuery(ctx context.Context, target Target, query string) ([]float64, error) {
	vectors, err := r.embedSource(ctx, target, []string{query}, "search_query")
	if err != nil {
		return nil, err
	}
	if len(vectors) != 1 {
		return nil, errors.New("invalid search query embedding")
	}
	return vectors[0], nil
}

func (r *Router) embedSource(ctx context.Context, target Target, texts []string, inputType string) ([][]float64, error) {
	if target.Empty() || r.SourceEmbeddingTarget() != target {
		return nil, errors.New("OpenRouter source embedding unavailable")
	}
	settings := r.Settings()
	if reason := r.blocked(target, &Request{FreeOnly: true}, settings); reason != "" {
		return nil, errors.New(reason)
	}
	limit := settings.FreeDailyLimit
	if limit > 0 {
		limit = limit * 8 / 10
		if limit == 0 {
			return nil, errors.New("free quota reserved for content evaluation")
		}
	}
	if err := r.reserveFreeAttempt(ctx, target, limit); err != nil {
		return nil, err
	}
	started := time.Now()
	vectors, err := r.OpenRouter.embedSource(ctx, target.Model, texts, inputType)
	r.countFree(target, err)
	if r.OnCall != nil {
		r.OnCall(Call{Role: RoleEmbed, Target: target, Started: started, Err: err})
	}
	return vectors, err
}

// Embed — эмбеддинги роли embed.
func (r *Router) Embed(ctx context.Context, texts []string) ([][]float64, error) {
	primary, fallback, _ := r.Resolve(ctx, RoleEmbed)
	for _, t := range []Target{primary, fallback} {
		if t.Empty() {
			continue
		}
		p, err := r.provider(t)
		if err != nil {
			continue
		}
		settings := r.Settings()
		if r.blocked(t, &Request{}, settings) != "" {
			continue
		}
		if err := checkCallGate(ctx, t); err != nil {
			return nil, err
		}
		if err := r.reserveFreeAttempt(ctx, t, settings.FreeDailyLimit); err != nil {
			return nil, err
		}
		started := time.Now()
		out, err := p.Embed(ctx, t.Model, texts)
		r.countFree(t, err)
		if r.OnCall != nil {
			r.OnCall(Call{Role: RoleEmbed, Target: t, Started: started, Err: err})
		}
		if err == nil {
			return out, nil
		}
	}
	return nil, errors.New("эмбеддинги недоступны")
}
