// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/strongo/aichat/ai"
)

func TestStructuredOutputCompatProvider_Name(t *testing.T) {
	p := &StructuredOutputCompatProvider{Upstream: &stubUpstream{name: "upstream-name"}}
	if got := p.Name(); got != "upstream-name" {
		t.Errorf("Name() = %q, want %q", got, "upstream-name")
	}
}

func TestStructuredOutputCompatProvider_Stream_movesSchemaIntoSystem(t *testing.T) {
	upstream := &stubUpstream{events: []ai.Event{{Type: ai.EventCompleted}}}
	p := &StructuredOutputCompatProvider{Upstream: upstream}
	schema := json.RawMessage(`{"type":"object"}`)
	req := ai.ChatRequest{
		System:         "You are a router.",
		ResponseSchema: schema,
	}
	strict := true
	req.StrictSchema = &strict

	events := drain2(p.Stream(context.Background(), req))
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1 (passthrough)", len(events))
	}
	if upstream.gotReq.ResponseSchema != nil {
		t.Errorf("ResponseSchema = %s, want nil (must not reach an upstream that doesn't support json_schema)", upstream.gotReq.ResponseSchema)
	}
	if upstream.gotReq.StrictSchema != nil {
		t.Errorf("StrictSchema = %v, want nil", upstream.gotReq.StrictSchema)
	}
	wantSystem := "You are a router.\n\nRespond with ONLY a single JSON object -- no prose, no markdown code fences -- matching exactly this JSON Schema:\n" + string(schema)
	if upstream.gotReq.System != wantSystem {
		t.Errorf("System = %q, want %q", upstream.gotReq.System, wantSystem)
	}
}

func TestStructuredOutputCompatProvider_Stream_noSchemaLeavesRequestUnchanged(t *testing.T) {
	upstream := &stubUpstream{events: []ai.Event{{Type: ai.EventCompleted}}}
	p := &StructuredOutputCompatProvider{Upstream: upstream}
	req := ai.ChatRequest{System: "You are a router."}

	drain2(p.Stream(context.Background(), req))
	if upstream.gotReq.System != "You are a router." {
		t.Errorf("System = %q, want unchanged %q", upstream.gotReq.System, "You are a router.")
	}
	if upstream.gotReq.ResponseSchema != nil {
		t.Errorf("ResponseSchema = %s, want nil", upstream.gotReq.ResponseSchema)
	}
}

func TestStructuredOutputCompatProvider_Stream_emptySystemNoLeadingBlankLine(t *testing.T) {
	upstream := &stubUpstream{events: []ai.Event{{Type: ai.EventCompleted}}}
	p := &StructuredOutputCompatProvider{Upstream: upstream}
	schema := json.RawMessage(`{"type":"object"}`)
	req := ai.ChatRequest{ResponseSchema: schema}

	drain2(p.Stream(context.Background(), req))
	wantSystem := "Respond with ONLY a single JSON object -- no prose, no markdown code fences -- matching exactly this JSON Schema:\n" + string(schema)
	if upstream.gotReq.System != wantSystem {
		t.Errorf("System = %q, want %q", upstream.gotReq.System, wantSystem)
	}
}
