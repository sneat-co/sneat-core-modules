// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"errors"
	"iter"
	"testing"

	"github.com/strongo/aichat/ai"
)

func TestMeteringLLMProvider_Name(t *testing.T) {
	m := &MeteringLLMProvider{Upstream: &stubUpstream{name: "upstream-name"}}
	if got := m.Name(); got != "upstream-name" {
		t.Errorf("Name() = %q, want %q", got, "upstream-name")
	}
}

func TestMeteringLLMProvider_Stream_noSinkAttached(t *testing.T) {
	upstream := &stubUpstream{events: []ai.Event{{Type: ai.EventStarted}, {Type: ai.EventCompleted}}}
	m := &MeteringLLMProvider{Upstream: upstream}
	events := drain2(m.Stream(context.Background(), ai.ChatRequest{}))
	if len(events) != 2 {
		t.Fatalf("got %d events, want 2 (passthrough with no sink attached)", len(events))
	}
}

func TestMeteringLLMProvider_Stream_sinkObservesEveryNonErrorEvent(t *testing.T) {
	upstream := &stubUpstream{events: []ai.Event{{Type: ai.EventStarted, Model: "m1"}, {Type: ai.EventCompleted}}}
	m := &MeteringLLMProvider{Upstream: upstream}
	var observed []ai.Event
	ctx := WithDecisionEventSink(context.Background(), func(ev ai.Event) { observed = append(observed, ev) })
	events := drain2(m.Stream(ctx, ai.ChatRequest{}))
	if len(events) != 2 {
		t.Fatalf("got %d events, want 2", len(events))
	}
	if len(observed) != 2 || observed[0].Model != "m1" {
		t.Fatalf("sink did not observe both events: %+v", observed)
	}
}

// errorUpstream yields exactly one (event, error) pair — the sink must NOT
// be invoked for it (only non-error events are observed).
type errorUpstream struct{}

func (errorUpstream) Name() string { return "error-upstream" }
func (errorUpstream) Stream(context.Context, ai.ChatRequest) iter.Seq2[ai.Event, error] {
	return func(yield func(ai.Event, error) bool) {
		yield(ai.Event{Type: ai.EventError}, errors.New("boom"))
	}
}

func TestMeteringLLMProvider_Stream_sinkSkipsErrorEvents(t *testing.T) {
	m := &MeteringLLMProvider{Upstream: errorUpstream{}}
	var observed []ai.Event
	ctx := WithDecisionEventSink(context.Background(), func(ev ai.Event) { observed = append(observed, ev) })
	events := drain2(m.Stream(ctx, ai.ChatRequest{}))
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1", len(events))
	}
	if len(observed) != 0 {
		t.Errorf("sink observed an error event: %+v", observed)
	}
}

func TestMeteringLLMProvider_telemetryObserverIncludesFailedAttempt(t *testing.T) {
	m := &MeteringLLMProvider{Upstream: errorUpstream{}}
	var provider string
	var observedErr error
	ctx := WithDecisionCallStart(context.Background(), func(p string, _ ai.ChatRequest) { provider = p })
	ctx = WithDecisionEventObserver(ctx, func(_ ai.Event, err error) { observedErr = err })
	_ = drain2(m.Stream(ctx, ai.ChatRequest{}))
	if provider != "error-upstream" || observedErr == nil {
		t.Fatalf("provider=%q error=%v", provider, observedErr)
	}
}

func TestMeteringLLMProvider_Stream_stopsWhenYieldReturnsFalse(t *testing.T) {
	upstream := &stubUpstream{events: []ai.Event{{Type: ai.EventStarted}, {Type: ai.EventTextDelta}, {Type: ai.EventCompleted}}}
	m := &MeteringLLMProvider{Upstream: upstream}
	var got []ai.Event
	stream := m.Stream(context.Background(), ai.ChatRequest{})
	stream(func(ev ai.Event, _ error) bool {
		got = append(got, ev)
		return len(got) < 1 // stop after the first event
	})
	if len(got) != 1 {
		t.Fatalf("got %d events, want exactly 1 (stream should stop when yield returns false)", len(got))
	}
}

// drain2 mirrors router_test.go's drain but takes the iter.Seq2 shape
// directly (Stream's return type), avoiding an import cycle on test-only
// helpers between the two test files.
func drain2(stream func(yield func(ai.Event, error) bool)) []ai.Event {
	var out []ai.Event
	stream(func(ev ai.Event, _ error) bool {
		out = append(out, ev)
		return true
	})
	return out
}
