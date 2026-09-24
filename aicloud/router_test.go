// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"iter"
	"testing"

	"github.com/strongo/aichat/ai"
)

type stubUpstream struct {
	name    string
	gotReq  ai.ChatRequest
	events  []ai.Event
	streams int
}

func (s *stubUpstream) Name() string { return s.name }

func (s *stubUpstream) Stream(_ context.Context, req ai.ChatRequest) iter.Seq2[ai.Event, error] {
	s.gotReq = req
	s.streams++
	return func(yield func(ai.Event, error) bool) {
		for _, ev := range s.events {
			if !yield(ev, nil) {
				return
			}
		}
	}
}

func drain(stream func(yield func(ai.Event, error) bool)) []ai.Event {
	var out []ai.Event
	stream(func(ev ai.Event, _ error) bool {
		out = append(out, ev)
		return true
	})
	return out
}

func TestRouter_resolvesAutoToDefaultModel(t *testing.T) {
	up := &stubUpstream{events: []ai.Event{{Type: ai.EventCompleted}}}
	r := NewRouter(up, "claude-haiku-4-5")
	drain(r.Stream(context.Background(), ai.ChatRequest{Model: ai.ModelAuto}))
	if up.gotReq.Model != "claude-haiku-4-5" {
		t.Errorf("Model = %q, want default", up.gotReq.Model)
	}

	drain(r.Stream(context.Background(), ai.ChatRequest{}))
	if up.gotReq.Model != "claude-haiku-4-5" {
		t.Errorf("empty Model = %q, want default", up.gotReq.Model)
	}
}

func TestRouter_allowsExplicitAllowedModel(t *testing.T) {
	up := &stubUpstream{events: []ai.Event{{Type: ai.EventCompleted}}}
	r := NewRouter(up, "default-model", "opus-1", "sonnet-1")
	drain(r.Stream(context.Background(), ai.ChatRequest{Model: "opus-1"}))
	if up.gotReq.Model != "opus-1" {
		t.Errorf("Model = %q, want opus-1", up.gotReq.Model)
	}
	if up.streams != 1 {
		t.Errorf("upstream called %d times, want 1", up.streams)
	}
}

func TestRouter_rejectsDisallowedModel(t *testing.T) {
	up := &stubUpstream{events: []ai.Event{{Type: ai.EventCompleted}}}
	r := NewRouter(up, "default-model")
	events := drain(r.Stream(context.Background(), ai.ChatRequest{Model: "gpt-5"}))
	if up.streams != 0 {
		t.Fatalf("upstream must not be called for a disallowed model, called %d times", up.streams)
	}
	if len(events) != 1 || events[0].Type != ai.EventError || events[0].Error == nil || events[0].Error.Code != ai.ErrCodeInvalid {
		t.Fatalf("got %+v, want a single ErrCodeInvalid error event", events)
	}
}

func TestRouter_noUpstreamConfigured(t *testing.T) {
	r := NewRouter(nil, "default-model")
	events := drain(r.Stream(context.Background(), ai.ChatRequest{}))
	if len(events) != 1 || events[0].Type != ai.EventError || events[0].Error == nil || events[0].Error.Code != ai.ErrCodeUpstream {
		t.Fatalf("got %+v, want a single ErrCodeUpstream error event", events)
	}
}

func TestRouter_name(t *testing.T) {
	if (&Router{}).Name() == "" {
		t.Error("Name() must not be empty")
	}
}
