// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"iter"

	"github.com/strongo/aichat/ai"
)

type decisionEventSinkKey struct{}

// WithDecisionEventSink attaches sink to ctx: MeteringLLMProvider.Stream
// (below) invokes it for every non-error event the wrapped provider yields
// during that call. api4aicloud's Decision handler uses this to capture the
// Jev inference's actual model and token usage — decision.Provider.Decide
// itself returns neither, so there is no other way to meter or report them.
func WithDecisionEventSink(ctx context.Context, sink func(ai.Event)) context.Context {
	return context.WithValue(ctx, decisionEventSinkKey{}, sink)
}

// MeteringLLMProvider wraps an ai.LLMProvider so a per-call sink attached via
// WithDecisionEventSink observes every event alongside the normal consumer.
// Wire it once around the upstream passed to ai/decision/llmdecider; it is a
// transparent passthrough when no sink is attached (e.g. for plain chat use).
type MeteringLLMProvider struct {
	Upstream ai.LLMProvider
}

// Name implements ai.LLMProvider.
func (m *MeteringLLMProvider) Name() string { return m.Upstream.Name() }

// Stream implements ai.LLMProvider.
func (m *MeteringLLMProvider) Stream(ctx context.Context, req ai.ChatRequest) iter.Seq2[ai.Event, error] {
	sink, _ := ctx.Value(decisionEventSinkKey{}).(func(ai.Event))
	return func(yield func(ai.Event, error) bool) {
		for ev, err := range m.Upstream.Stream(ctx, req) {
			if sink != nil && err == nil {
				sink(ev)
			}
			if !yield(ev, err) {
				return
			}
		}
	}
}
