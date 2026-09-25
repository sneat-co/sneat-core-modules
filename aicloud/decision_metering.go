// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"iter"

	"github.com/strongo/aichat/ai"
)

type decisionEventSinkKey struct{}
type decisionEventObserverKey struct{}
type decisionCallStartKey struct{}

// WithDecisionEventSink attaches sink to ctx: MeteringLLMProvider.Stream
// (below) invokes it for every non-error event the wrapped provider yields
// during that call. api4aicloud's Decision handler uses this to capture the
// Jev inference's actual model and token usage — decision.Provider.Decide
// itself returns neither, so there is no other way to meter or report them.
func WithDecisionEventSink(ctx context.Context, sink func(ai.Event)) context.Context {
	return context.WithValue(ctx, decisionEventSinkKey{}, sink)
}

// WithDecisionEventObserver includes terminal provider failures that the
// metering sink intentionally skips. It is used for telemetry only.
func WithDecisionEventObserver(ctx context.Context, observer func(ai.Event, error)) context.Context {
	return context.WithValue(ctx, decisionEventObserverKey{}, observer)
}

// WithDecisionCallStart observes the beginning of each actual upstream
// inference, including calls that fail before an EventStarted frame.
func WithDecisionCallStart(ctx context.Context, start func(string, ai.ChatRequest)) context.Context {
	return context.WithValue(ctx, decisionCallStartKey{}, start)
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
	observer, _ := ctx.Value(decisionEventObserverKey{}).(func(ai.Event, error))
	start, _ := ctx.Value(decisionCallStartKey{}).(func(string, ai.ChatRequest))
	return func(yield func(ai.Event, error) bool) {
		if start != nil {
			start(m.Upstream.Name(), req)
		}
		for ev, err := range m.Upstream.Stream(ctx, req) {
			if observer != nil {
				observer(ev, err)
			}
			if sink != nil && err == nil {
				sink(ev)
			}
			if !yield(ev, err) {
				return
			}
		}
	}
}
