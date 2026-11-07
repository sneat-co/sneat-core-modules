// Copyright 2026 Sneat.app

package api4aicloud

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/telemetry"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/cloudproto"
	"github.com/strongo/aichat/ai/decision"
)

type captureTelemetry struct {
	events []telemetry.Event
	err    error
}

func (c *captureTelemetry) Publish(_ context.Context, e telemetry.Event) error {
	c.events = append(c.events, e)
	return c.err
}

func TestInteractionNoAIAndAuthenticatedIdentity(t *testing.T) {
	withAuth(t, "verified-user")
	sink := &captureTelemetry{}
	h := newTestHandler(t, simpleLLM("unused", "m1"), decision.Chain{}, newFakeUsageStore())
	h.cfg.Telemetry = sink
	report := cloudproto.InteractionReport{
		InteractionID: uuid.NewString(), Product: "sneat", UserMessageChars: 12, UserMessageWords: 3,
		DetectionSteps:   []cloudproto.DetectionStep{{Method: "deterministic", Result: "calendar.show"}},
		ActionExecutions: []cloudproto.ActionExecution{{Action: "calendar.show", Status: "succeeded"}},
		Status:           "completed", Outcome: "action_succeeded",
	}
	b, _ := json.Marshal(report)
	rr := httptest.NewRecorder()
	h.Interaction(rr, httptest.NewRequest(http.MethodPost, "/v0/ai/interactions", bytes.NewReader(b)))
	if rr.Code != http.StatusAccepted {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	if len(sink.events) != 1 {
		t.Fatalf("events = %d", len(sink.events))
	}
	e := sink.events[0]
	if e.UserID != "verified-user" || e.EventType != "interaction" || e.InteractionID != report.InteractionID {
		t.Fatalf("event = %+v", e)
	}
	if bytes.Contains([]byte(e.Payload), []byte("verified-user")) {
		t.Fatal("identity leaked into client payload")
	}
}

func TestInteractionTelemetryFailureDoesNotFailRequest(t *testing.T) {
	withAuth(t, "u1")
	h := newTestHandler(t, simpleLLM("unused", "m1"), decision.Chain{}, newFakeUsageStore())
	h.cfg.Telemetry = &captureTelemetry{err: errors.New("destination unavailable")}
	b, _ := json.Marshal(cloudproto.InteractionReport{InteractionID: uuid.NewString(), Product: "sneat", Status: "completed"})
	rr := httptest.NewRecorder()
	h.Interaction(rr, httptest.NewRequest(http.MethodPost, "/v0/ai/interactions", bytes.NewReader(b)))
	if rr.Code != http.StatusAccepted {
		t.Fatalf("status = %d", rr.Code)
	}
}

func TestOldChatRequestEmitsServerAICallWithoutRawMessage(t *testing.T) {
	withAuth(t, "u1")
	sink := &captureTelemetry{}
	h := newTestHandler(t, simpleLLM("hello", "model-1"), decision.Chain{}, newFakeUsageStore())
	h.cfg.Telemetry = sink
	b, _ := json.Marshal(ai.ChatRequest{Product: "sneat", Messages: []ai.Message{{Role: ai.RoleUser, Text: "private message"}}})
	rr := httptest.NewRecorder()
	h.Chat(rr, httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewReader(b)))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	if len(sink.events) != 1 {
		t.Fatalf("events = %d", len(sink.events))
	}
	e := sink.events[0]
	if e.EventType != "ai_call" || e.UserID != "u1" || e.InteractionID == "" {
		t.Fatalf("event = %+v", e)
	}
	if bytes.Contains([]byte(e.Payload), []byte("private message")) {
		t.Fatal("raw prompt in telemetry")
	}
	var payload struct {
		Status           string   `json:"status"`
		UserMessageChars int      `json:"user_message_chars"`
		Usage            ai.Usage `json:"usage"`
	}
	if err := json.Unmarshal([]byte(e.Payload), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Status != "completed" || payload.UserMessageChars != len("private message") || payload.Usage.InputTokens != 10 {
		t.Fatalf("payload = %+v", payload)
	}
}

func TestInteractionRejectsFreeFormTelemetryText(t *testing.T) {
	withAuth(t, "u1")
	sink := &captureTelemetry{}
	h := newTestHandler(t, simpleLLM("unused", "m1"), decision.Chain{}, newFakeUsageStore())
	h.cfg.Telemetry = sink
	for _, report := range []cloudproto.InteractionReport{
		{InteractionID: uuid.NewString(), Product: "sneat", Status: "completed", ClientContext: &ai.ClientContext{Feature: "private user input"}},
		{InteractionID: uuid.NewString(), Product: "sneat", Status: "completed", DetectionSteps: []cloudproto.DetectionStep{{Method: "deterministic", Actions: []string{"token=secret value"}}}},
		{InteractionID: uuid.NewString(), Product: "sneat", Status: "completed", ActionExecutions: []cloudproto.ActionExecution{{Action: "calendar.create", Code: "raw provider error with spaces"}}},
	} {
		b, _ := json.Marshal(report)
		rr := httptest.NewRecorder()
		h.Interaction(rr, httptest.NewRequest(http.MethodPost, "/v0/ai/interactions", bytes.NewReader(b)))
		if rr.Code != http.StatusBadRequest {
			t.Errorf("status = %d for %+v", rr.Code, report)
		}
	}
	if len(sink.events) != 0 {
		t.Fatalf("published %d invalid reports", len(sink.events))
	}
}

func TestChatKeepsWorkingWithInvalidOptionalClientContext(t *testing.T) {
	withAuth(t, "u1")
	sink := &captureTelemetry{}
	h := newTestHandler(t, simpleLLM("hello", "model-1"), decision.Chain{}, newFakeUsageStore())
	h.cfg.Telemetry = sink
	b, _ := json.Marshal(ai.ChatRequest{Product: "sneat", ClientContext: &ai.ClientContext{Feature: "private user input"}, Messages: []ai.Message{{Role: ai.RoleUser, Text: "private message"}}})
	rr := httptest.NewRecorder()
	h.Chat(rr, httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewReader(b)))
	if rr.Code != http.StatusOK || len(sink.events) != 1 || sink.events[0].Feature != "" {
		t.Fatalf("status=%d events=%+v", rr.Code, sink.events)
	}
}

func TestDecisionLinksMultipleModelCallsToOneInteraction(t *testing.T) {
	withAuth(t, "u1")
	sink := &captureTelemetry{}
	wrapped := &aicloud.MeteringLLMProvider{Upstream: &fakeLLM{events: []ai.Event{
		{Type: ai.EventStarted, Provider: "anthropic", Model: "small-v1"},
		{Type: ai.EventCompleted, Usage: &ai.Usage{InputTokens: 10, OutputTokens: 2}},
	}}}
	chain := decision.Chain{Providers: []decision.Provider{
		fakeLLMBackedDecider{llm: wrapped, ok: false},
		fakeLLMBackedDecider{llm: wrapped, ok: true},
	}}
	h := newTestHandler(t, nil, chain, newFakeUsageStore())
	h.cfg.Telemetry = sink
	id := uuid.NewString()
	b, _ := json.Marshal(decision.Request{Product: "sneat", InteractionID: id, Text: "hello", Taxonomy: taxonomy()})
	rr := httptest.NewRecorder()
	h.Decision(rr, httptest.NewRequest(http.MethodPost, "/v0/ai/decision", bytes.NewReader(b)))
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	calls, detection := 0, 0
	for _, e := range sink.events {
		if e.InteractionID != id || e.UserID != "u1" {
			t.Fatalf("event miscorrelated: %+v", e)
		}
		switch e.EventType {
		case "ai_call":
			calls++
			var p aiCallObservation
			if err := json.Unmarshal([]byte(e.Payload), &p); err != nil || p.ModelTier != "decision" || p.Usage.InputTokens != 10 {
				t.Fatalf("call payload=%+v err=%v", p, err)
			}
		case "detection":
			detection++
		}
	}
	if calls != 2 || detection != 1 {
		t.Fatalf("calls=%d detection=%d", calls, detection)
	}
}

func TestCancelledCallStillEmitsCancellation(t *testing.T) {
	sink := &captureTelemetry{}
	h := newTestHandler(t, nil, decision.Chain{}, newFakeUsageStore())
	h.cfg.Telemetry = sink
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h.emitAICall(ctx, newAICall(time.Now()), uuid.NewString(), "u1", "sneat", nil)
	if len(sink.events) != 1 {
		t.Fatalf("events=%d", len(sink.events))
	}
	var p aiCallObservation
	if err := json.Unmarshal([]byte(sink.events[0].Payload), &p); err != nil || p.Status != "cancelled" {
		t.Fatalf("status=%q err=%v", p.Status, err)
	}
}

func TestDecisionFailureBeforeStartedStillEmitsAICall(t *testing.T) {
	withAuth(t, "u1")
	sink := &captureTelemetry{}
	wrapped := &aicloud.MeteringLLMProvider{Upstream: &fakeLLM{err: errors.New("connection refused")}}
	chain := decision.Chain{Providers: []decision.Provider{fakeLLMBackedDecider{llm: wrapped}}}
	h := newTestHandler(t, nil, chain, newFakeUsageStore())
	h.cfg.Telemetry = sink
	b, _ := json.Marshal(decision.Request{Product: "sneat", Text: "hello", Taxonomy: taxonomy()})
	rr := httptest.NewRecorder()
	h.Decision(rr, httptest.NewRequest(http.MethodPost, "/v0/ai/decision", bytes.NewReader(b)))
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d", rr.Code)
	}
	if len(sink.events) != 2 || sink.events[0].EventType != "ai_call" {
		t.Fatalf("events=%+v", sink.events)
	}
	var call aiCallObservation
	if err := json.Unmarshal([]byte(sink.events[0].Payload), &call); err != nil || call.Status != "provider_error" || call.Provider != "fake" || call.CompletedAt.IsZero() {
		t.Fatalf("call=%+v err=%v", call, err)
	}
}

func TestKnownZeroUsageAndSupplierArePreserved(t *testing.T) {
	withAuth(t, "u1")
	sink := &captureTelemetry{}
	h := newTestHandler(t, &fakeLLM{events: []ai.Event{
		{Type: ai.EventStarted, Provider: "openai-compatible", Model: "deepseek-chat"},
		{Type: ai.EventCompleted, Usage: &ai.Usage{InputTokens: 2, OutputTokens: 0}},
	}}, decision.Chain{}, newFakeUsageStore())
	h.cfg.Telemetry, h.cfg.ProviderName = sink, "deepseek"
	b, _ := json.Marshal(ai.ChatRequest{Product: "sneat", Messages: []ai.Message{{Role: ai.RoleUser, Text: "hi"}}})
	rr := httptest.NewRecorder()
	h.Chat(rr, httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewReader(b)))
	if rr.Code != http.StatusOK || len(sink.events) != 1 {
		t.Fatalf("status=%d events=%+v", rr.Code, sink.events)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(sink.events[0].Payload), &payload); err != nil {
		t.Fatal(err)
	}
	usage, ok := payload["usage"].(map[string]any)
	if payload["provider"] != "deepseek" || payload["adapter"] != "openai-compatible" || !ok || usage["outputTokens"] != float64(0) {
		t.Fatalf("payload=%+v", payload)
	}
}

func TestAICallDurationStopsAtProviderCompletion(t *testing.T) {
	sink := &captureTelemetry{}
	h := newTestHandler(t, nil, decision.Chain{}, newFakeUsageStore())
	h.cfg.Telemetry = sink
	start := time.Date(2026, 9, 25, 20, 0, 0, 0, time.UTC)
	h.cfg.Now = func() time.Time { return start.Add(10 * time.Second) }
	call := newAICall(start)
	call.observe(ai.Event{Type: ai.EventCompleted}, nil, start.Add(120*time.Millisecond))
	h.emitAICall(context.Background(), call, uuid.NewString(), "u1", "sneat", nil)
	var p aiCallObservation
	if err := json.Unmarshal([]byte(sink.events[0].Payload), &p); err != nil {
		t.Fatal(err)
	}
	if p.DurationMS != 120 || !p.CompletedAt.Equal(start.Add(120*time.Millisecond)) {
		t.Fatalf("completion includes later publication: %+v", p)
	}
}

func TestDecisionCallMeasuresInferenceRequestAndProviderTimeout(t *testing.T) {
	start := time.Date(2026, 9, 25, 20, 0, 0, 0, time.UTC)
	req := ai.ChatRequest{
		Model:    "decision-model",
		System:   "classify the request",
		Messages: []ai.Message{{Role: ai.RoleUser, Text: "create a reminder"}},
	}
	var captured capturedDecisionInference
	captured.start("fake", req, start)
	if len(captured.calls) != 1 {
		t.Fatal("missing decision call")
	}
	call := &captured.calls[0]
	if call.Model != "decision-model" || call.UserMessageChars != len("create a reminder") ||
		call.UserMessageWords != 3 || call.ContextMessageCount != 1 || call.ContextChars < call.UserMessageChars {
		t.Fatalf("decision measurements=%+v", call)
	}
	call.observe(ai.Event{Type: ai.EventError}, context.DeadlineExceeded, start.Add(time.Second))
	if call.Status != "timeout" || !call.CompletedAt.Equal(start.Add(time.Second)) {
		t.Fatalf("deadline observation=%+v", call)
	}
	call.observe(ai.Event{Type: ai.EventError, Error: &ai.Error{Code: ai.ErrCodeCanceled}},
		nil, start.Add(2*time.Second))
	if call.Status != "cancelled" || call.ErrorCode != ai.ErrCodeCanceled {
		t.Fatalf("normalized cancellation=%+v", call)
	}
}

type brokenBodyReader struct{}

func (brokenBodyReader) Read(p []byte) (n int, err error) {
	return 0, errors.New("read failed")
}

func TestInteraction_AuthFailure(t *testing.T) {
	withAuth(t, "")
	h := newTestHandler(t, nil, decision.Chain{}, newFakeUsageStore())
	rr := httptest.NewRecorder()
	h.Interaction(rr, httptest.NewRequest(http.MethodPost, "/v0/ai/interactions", bytes.NewReader([]byte("{}"))))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rr.Code)
	}
}

func TestInteraction_ReadBodyError(t *testing.T) {
	withAuth(t, "u1")
	h := newTestHandler(t, nil, decision.Chain{}, newFakeUsageStore())
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/interactions", brokenBodyReader{})
	req.ContentLength = 40
	h.Interaction(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", rr.Code)
	}
}

func TestInteraction_ForbiddenProduct(t *testing.T) {
	withAuth(t, "u1")
	h := newTestHandler(t, nil, decision.Chain{}, newFakeUsageStore())
	report := InteractionReport{
		InteractionID: uuid.NewString(), Product: "forbidden-product", Status: "completed",
	}
	b, _ := json.Marshal(report)
	rr := httptest.NewRecorder()
	h.Interaction(rr, httptest.NewRequest(http.MethodPost, "/v0/ai/interactions", bytes.NewReader(b)))
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rr.Code)
	}
}

func TestObserve_Usage_CacheTokens(t *testing.T) {
	var o aiCallObservation
	o.observe(ai.Event{
		Usage: &ai.Usage{
			InputTokens:      10,
			OutputTokens:     20,
			CacheReadTokens:  5,
			CacheWriteTokens: 15,
			ReasoningTokens:  7,
		},
	}, nil, time.Now())
	if o.Usage == nil || o.Usage.CacheReadTokens == nil || *o.Usage.CacheReadTokens != 5 ||
		o.Usage.CacheWriteTokens == nil || *o.Usage.CacheWriteTokens != 15 ||
		o.Usage.ReasoningTokens == nil || *o.Usage.ReasoningTokens != 7 {
		t.Fatalf("unexpected usage: %+v", o.Usage)
	}
}

func TestObserve_ContextCanceledAndErrorCodes(t *testing.T) {
	var o aiCallObservation
	o.observe(ai.Event{Type: ai.EventError}, context.Canceled, time.Now())
	if o.Status != "cancelled" {
		t.Fatalf("expected cancelled, got %s", o.Status)
	}

	var o2 aiCallObservation
	o2.observe(ai.Event{
		Type:  ai.EventError,
		Error: &ai.Error{Code: "deadline_exceeded"},
	}, nil, time.Now())
	if o2.Status != "timeout" {
		t.Fatalf("expected timeout, got %s", o2.Status)
	}
}

func TestValidReport_ValidationBranches(t *testing.T) {
	if validReport(InteractionReport{InteractionID: "invalid"}) {
		t.Fatal("expected invalid for non-uuid interaction ID")
	}
	if validReport(InteractionReport{
		InteractionID:      uuid.NewString(),
		RetryOfInteraction: "invalid",
		Status:             "completed",
	}) {
		t.Fatal("expected invalid for non-uuid retry interaction ID")
	}
	if validReport(InteractionReport{
		InteractionID:    uuid.NewString(),
		UserMessageChars: -1,
		Status:           "completed",
	}) {
		t.Fatal("expected invalid for negative UserMessageChars")
	}
	if validReport(InteractionReport{
		InteractionID: uuid.NewString(),
		Status:        "completed",
		DetectionSteps: []cloudproto.DetectionStep{{
			Method: "",
		}},
	}) {
		t.Fatal("expected invalid for empty detection method")
	}
	badConf := -0.5
	if validReport(InteractionReport{
		InteractionID: uuid.NewString(),
		Status:        "completed",
		DetectionSteps: []cloudproto.DetectionStep{{
			Method:     "rule",
			Confidence: &badConf,
		}},
	}) {
		t.Fatal("expected invalid for negative confidence")
	}
}

func TestValidClientContext_InstallationID(t *testing.T) {
	c := &ai.ClientContext{
		InstallationID: "invalid-uuid",
	}
	if validClientContext(c) {
		t.Fatal("expected invalid for non-uuid installation ID")
	}
	c.InstallationID = uuid.NewString()
	if !validClientContext(c) {
		t.Fatal("expected valid for uuid installation ID")
	}
}

func TestValidDimensionAndSafeDimension(t *testing.T) {
	if validDimension("too-long-string-for-small-limit", 5) {
		t.Fatal("expected false for string exceeding max")
	}
	if safeDimension("contains\ninvalid\tcontrol") != "" {
		t.Fatal("expected empty string for unsafe dimension")
	}
}

func TestEmit_WithClientContext(t *testing.T) {
	sink := &captureTelemetry{}
	h := newTestHandler(t, nil, decision.Chain{}, newFakeUsageStore())
	h.cfg.Telemetry = sink
	instID := uuid.NewString()
	client := &ai.ClientContext{
		InstallationID: instID,
		SessionID:      "sess-1",
		ConversationID: "conv-1",
		Feature:        "chat",
		Client:         ai.ClientInfo{Type: "mobile", Name: "ios", Version: "1.0"},
		Platform:       ai.PlatformInfo{OS: "ios", Arch: "arm64"},
		Locale:         "en-US",
	}
	h.emit(context.Background(), telemetry.Event{InteractionID: "i1"}, client)
	if len(sink.events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(sink.events))
	}
	ev := sink.events[0]
	if ev.InstallationID != instID || ev.Feature != "chat" || ev.Locale != "en-US" || ev.ClientName != "ios" {
		t.Fatalf("unexpected emitted event: %+v", ev)
	}
}
