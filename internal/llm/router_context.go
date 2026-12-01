package llm

import (
	"context"
)

type callGateKey struct{}
type callReportKey struct{}
type autopilotFreeFallbackKey struct{}
type autopilotPaidNemotronFallbackKey struct{}
type freeOnlyContextKey struct{}
type freeDiscoveryKey struct{}

// WithFreeDiscovery allows the warm worker to buy only a selected post's
// Nemotron assessment. Source search and unrelated work retain free routing.
func WithFreeDiscovery(ctx context.Context) context.Context {
	return context.WithValue(ctx, freeDiscoveryKey{}, true)
}

// WithFreeOnly prohibits paid configured fallbacks for every nested model
// request. Budget gates remain authoritative for all actual free attempts.
func WithFreeOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, freeOnlyContextKey{}, true)
}

// WithSourceAutopilotPaidNemotronFallback permits a small paid Nemotron
// reserve ONLY after the public autopilot encounters a free-model rate limit.
// The caller must also install the database-backed paid spend gate.
func WithSourceAutopilotPaidNemotronFallback(ctx context.Context) context.Context {
	return context.WithValue(ctx, autopilotPaidNemotronFallbackKey{}, true)
}

// WithSourceAutopilotFreeFallback allows a single no-charge OpenRouter free
// router attempt when a configured OpenRouter model returned HTTP 403.
// This opt-in is used only by the public source-autopilot worker, never by
// ordinary chat, publication or private requests.
func WithSourceAutopilotFreeFallback(ctx context.Context) context.Context {
	return context.WithValue(ctx, autopilotFreeFallbackKey{}, true)
}

// WithCallReport receives the actual provider-reported cost for each attempt.
// It is scoped to the request context and is called even when the provider
// returns an error. A nil response reports zero (cost is unknown).
func WithCallReport(ctx context.Context, report func(context.Context, Target, *Response, error) error) context.Context {
	return context.WithValue(ctx, callReportKey{}, report)
}

func reportCall(ctx context.Context, target Target, resp *Response, err error) error {
	if report, ok := ctx.Value(callReportKey{}).(func(context.Context, Target, *Response, error) error); ok && report != nil {
		return report(ctx, target, resp, err)
	}
	return nil
}

// WithCallGate checks every actual provider attempt, including fallbacks.
// A failed check prevents the provider call; existing router limits still apply.
func WithCallGate(ctx context.Context, gate func(context.Context, Target) error) context.Context {
	return context.WithValue(ctx, callGateKey{}, gate)
}

// WithAdditionalCallGate applies a local limit before reserving any parent
// quota. Both must approve the actual provider attempt.
func WithAdditionalCallGate(ctx context.Context, gate func(context.Context, Target) error) context.Context {
	parent, _ := ctx.Value(callGateKey{}).(func(context.Context, Target) error)
	return WithCallGate(ctx, func(call context.Context, target Target) error {
		if err := gate(call, target); err != nil {
			return err
		}
		if parent != nil {
			return parent(call, target)
		}
		return nil
	})
}

func checkCallGate(ctx context.Context, target Target) error {
	if gate, ok := ctx.Value(callGateKey{}).(func(context.Context, Target) error); ok && gate != nil {
		return gate(ctx, target)
	}
	return nil
}
