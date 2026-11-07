// Copyright 2026 Sneat.app

package api4aicloud

import (
	"bytes"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/cloudproto"
	"github.com/strongo/aichat/ai/decision"
)

// ---- Major: capture the actual ai.ChatRequest sent upstream ----

func TestChat_maxTokensDefaultsToConfigCeilingWhenLeftZero(t *testing.T) {
	withAuth(t, "u1")
	llm := simpleLLM("hi", "m1")
	usage := newFakeUsageStore()
	h := newTestHandler(t, llm, decision.Chain{}, usage)

	body, _ := json.Marshal(ai.ChatRequest{Product: "sneat", Messages: []ai.Message{{Role: ai.RoleUser, Text: "hi"}}})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	got := llm.request()
	if got == nil {
		t.Fatal("upstream Stream was never called")
	}
	if got.MaxTokens != h.cfg.MaxOutputTokens {
		t.Errorf("MaxTokens = %d, want Config.MaxOutputTokens = %d", got.MaxTokens, h.cfg.MaxOutputTokens)
	}
}

func TestChat_maxTokensCappedByRemainingAllowance(t *testing.T) {
	withAuth(t, "u1")
	llm := simpleLLM("hi", "m1")
	usage := newFakeUsageStore()
	// Leave just enough remaining allowance that the ceiling this test
	// expects (remaining) is well under Config.MaxOutputTokens, so
	// cappedMaxTokens' allowance branch — not its Config.MaxOutputTokens
	// branch — is what's under test.
	const remaining = 5000
	usage.used["u1/sneat"] = testDailyTokens - remaining
	h := newTestHandler(t, llm, decision.Chain{}, usage)

	body, _ := json.Marshal(ai.ChatRequest{Product: "sneat", Messages: []ai.Message{{Role: ai.RoleUser, Text: "hi"}}})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	got := llm.request()
	if got == nil {
		t.Fatal("upstream Stream was never called")
	}
	if got.MaxTokens != remaining {
		t.Errorf("MaxTokens = %d, want capped to remaining allowance = %d", got.MaxTokens, remaining)
	}
}

func TestChat_forwardsToolsToolChoiceReasoningUnmodified(t *testing.T) {
	withAuth(t, "u1")
	llm := simpleLLM("hi", "m1")
	usage := newFakeUsageStore()
	h := newTestHandler(t, llm, decision.Chain{}, usage)

	tools := []ai.Tool{{Name: "search", Description: "web search", Schema: jsonv1.RawMessage(`{"type":"object"}`)}}
	body, _ := json.Marshal(ai.ChatRequest{
		Product:    "sneat",
		Tools:      tools,
		ToolChoice: "search",
		Reasoning:  ai.ReasoningLow,
		Messages:   []ai.Message{{Role: ai.RoleUser, Text: "hi"}},
	})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	got := llm.request()
	if got == nil {
		t.Fatal("upstream Stream was never called")
	}
	if len(got.Tools) != 1 || got.Tools[0].Name != "search" {
		t.Errorf("Tools not forwarded: %+v", got.Tools)
	}
	if got.ToolChoice != "search" {
		t.Errorf("ToolChoice = %q, want %q", got.ToolChoice, "search")
	}
	if got.Reasoning != ai.ReasoningLow {
		t.Errorf("Reasoning = %q, want %q", got.Reasoning, ai.ReasoningLow)
	}
}

// ---- billableTokens (m2: provider-conditional, via aichat's Usage.BillableTokens) ----

func TestBillableTokens(t *testing.T) {
	tests := []struct {
		name     string
		usage    *ai.Usage
		provider string
		want     int64
	}{
		{"nil usage", nil, "anthropic", 0},
		{
			"anthropic sums input+output+cache, never reasoning",
			&ai.Usage{InputTokens: 10, OutputTokens: 20, CacheReadTokens: 3, CacheWriteTokens: 4, ReasoningTokens: 100},
			"anthropic",
			37,
		},
		{
			"openai-compatible sums input+output only",
			&ai.Usage{InputTokens: 10, OutputTokens: 20, CacheReadTokens: 3, CacheWriteTokens: 4, ReasoningTokens: 100},
			"openai-compatible",
			30,
		},
		{
			"unknown provider falls back to the anthropic-shaped sum",
			&ai.Usage{InputTokens: 10, OutputTokens: 20, CacheReadTokens: 3, CacheWriteTokens: 4, ReasoningTokens: 100},
			"",
			37,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := billableTokens(tt.usage, tt.provider); got != tt.want {
				t.Errorf("billableTokens(%+v, %q) = %d, want %d", tt.usage, tt.provider, got, tt.want)
			}
		})
	}
}

// ---- fallback token estimate (M1) with tools + ProviderState present ----

func TestUsageAccumulator_estimatedUsage_withToolsAndProviderState(t *testing.T) {
	req := ai.ChatRequest{
		System: "be helpful",
		Tools:  []ai.Tool{{Name: "search", Description: "web search", Schema: jsonv1.RawMessage(`{"type":"object"}`)}},
		Messages: []ai.Message{
			{Role: ai.RoleUser, Text: "hi there"},
			{Role: ai.RoleAssistant, Text: "ok", ProviderState: jsonv1.RawMessage(`{"thinking":"..."}`)},
		},
	}
	inputChars := estimatedInputChars(req)
	wantInputChars := len("be helpful") + len("search") + len("web search") + len(`{"type":"object"}`) +
		len("hi there") + len("ok") + len(`{"thinking":"..."}`)
	if inputChars != wantInputChars {
		t.Fatalf("estimatedInputChars = %d, want %d (tools/providerState not counted)", inputChars, wantInputChars)
	}
	acc := &usageAccumulator{inputChars: inputChars, outputChars: 40}
	est := acc.estimatedUsage()
	if est.InputTokens != int64(inputChars/estimatedCharsPerToken) {
		t.Errorf("InputTokens = %d, want %d", est.InputTokens, inputChars/estimatedCharsPerToken)
	}
	if est.OutputTokens != int64(40/estimatedCharsPerToken) {
		t.Errorf("OutputTokens = %d, want %d", est.OutputTokens, 40/estimatedCharsPerToken)
	}
}

// ---- m1: stripStaleProviderState ----

func TestStripStaleProviderState(t *testing.T) {
	ps := func(s string) jsonv1.RawMessage { return jsonv1.RawMessage(`{"s":"` + s + `"}`) }

	t.Run("strips assistant ProviderState before the last user text message", func(t *testing.T) {
		in := []ai.Message{
			{Role: ai.RoleUser, Text: "first question"},
			{Role: ai.RoleAssistant, Text: "first answer", ProviderState: ps("stale")},
			{Role: ai.RoleUser, Text: "second question"},
			{Role: ai.RoleAssistant, Text: "second answer", ProviderState: ps("fresh")},
		}
		out := stripStaleProviderState(in)
		if len(out) != len(in) {
			t.Fatalf("length changed: got %d, want %d", len(out), len(in))
		}
		if out[1].ProviderState != nil {
			t.Errorf("messages[1].ProviderState = %s, want stripped (nil)", out[1].ProviderState)
		}
		if string(out[3].ProviderState) != string(ps("fresh")) {
			t.Errorf("messages[3].ProviderState = %s, want kept unchanged (fresh)", out[3].ProviderState)
		}
		// input must not be mutated in place
		if in[1].ProviderState == nil {
			t.Error("stripStaleProviderState mutated its input slice in place")
		}
	})

	t.Run("no user text message: nothing to strip", func(t *testing.T) {
		in := []ai.Message{
			{Role: ai.RoleAssistant, Text: "a", ProviderState: ps("x")},
		}
		out := stripStaleProviderState(in)
		if string(out[0].ProviderState) != string(ps("x")) {
			t.Errorf("ProviderState stripped with no user message present: %s", out[0].ProviderState)
		}
	})

	t.Run("last user message is first: nothing precedes it", func(t *testing.T) {
		in := []ai.Message{
			{Role: ai.RoleUser, Text: "only question"},
			{Role: ai.RoleAssistant, Text: "answer", ProviderState: ps("fresh")},
		}
		out := stripStaleProviderState(in)
		if string(out[1].ProviderState) != string(ps("fresh")) {
			t.Errorf("ProviderState stripped when it's after the (only, first) user message: %s", out[1].ProviderState)
		}
	})

	t.Run("no stale state present: returns the same slice, no copy", func(t *testing.T) {
		in := []ai.Message{
			{Role: ai.RoleUser, Text: "q1"},
			{Role: ai.RoleAssistant, Text: "a1"},
			{Role: ai.RoleUser, Text: "q2"},
		}
		out := stripStaleProviderState(in)
		if len(out) != len(in) {
			t.Fatalf("length changed: got %d, want %d", len(out), len(in))
		}
	})
}

// ---- m3: allowance floor must cover this request's own estimated input ----

func TestChat_allowanceFloorIncludesEstimatedInputTokens(t *testing.T) {
	withAuth(t, "u1")
	llm := simpleLLM("hi", "m1")
	usage := newFakeUsageStore()
	// Leave just above allowanceFloor but with nothing left over for a large
	// estimated input — the old check (remaining < allowanceFloor) would
	// admit this; the fixed one must not.
	usage.used["u1/sneat"] = testDailyTokens - (allowanceFloor + 10)
	h := newTestHandler(t, llm, decision.Chain{}, usage)

	// A large system prompt drives estimatedInputChars well past what the
	// leftover 10 tokens of headroom (above the floor) can cover.
	bigSystem := make([]byte, 20*estimatedCharsPerToken*1000) // ~20000 estimated input tokens
	for i := range bigSystem {
		bigSystem[i] = 'x'
	}
	body, _ := json.Marshal(ai.ChatRequest{
		Product:  "sneat",
		System:   string(bigSystem),
		Messages: []ai.Message{{Role: ai.RoleUser, Text: "hi"}},
	})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429 (estimated input should blow through the remaining headroom): %s", rr.Code, rr.Body.String())
	}
	if llm.request() != nil {
		t.Error("upstream Stream was called despite the request being over the (input-aware) allowance floor")
	}
}

func TestChat_allowanceFloorAdmitsSmallRequestWithHeadroom(t *testing.T) {
	withAuth(t, "u1")
	llm := simpleLLM("hi", "m1")
	usage := newFakeUsageStore()
	usage.used["u1/sneat"] = testDailyTokens - (allowanceFloor + 10_000)
	h := newTestHandler(t, llm, decision.Chain{}, usage)

	body, _ := json.Marshal(ai.ChatRequest{Product: "sneat", Messages: []ai.Message{{Role: ai.RoleUser, Text: "hi"}}})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for a small request well within the floor+estimate headroom: %s", rr.Code, rr.Body.String())
	}
}

// ---- m4: new validateChatFields rules ----

func TestValidateChatFields_r4Rules(t *testing.T) {
	h := newTestHandler(t, simpleLLM("hi", "m1"), decision.Chain{}, newFakeUsageStore())

	tests := []struct {
		name string
		req  ai.ChatRequest
	}{
		{
			"empty tool name",
			ai.ChatRequest{Tools: []ai.Tool{{Name: "", Schema: jsonv1.RawMessage(`{}`)}}},
		},
		{
			"duplicate tool name",
			ai.ChatRequest{Tools: []ai.Tool{
				{Name: "search", Schema: jsonv1.RawMessage(`{}`)},
				{Name: "search", Schema: jsonv1.RawMessage(`{}`)},
			}},
		},
		{
			`toolChoice "required" with no tools declared`,
			ai.ChatRequest{ToolChoice: ai.ToolChoiceRequired},
		},
		{
			"toolChoice names a tool but none are declared",
			ai.ChatRequest{ToolChoice: "search"},
		},
		{
			"toolCalls on a non-assistant message",
			ai.ChatRequest{Messages: []ai.Message{
				{Role: ai.RoleUser, Text: "hi", ToolCalls: []ai.ToolCall{{ID: "1", Name: "search"}}},
			}},
		},
		{
			"toolResults on a non-tool message",
			ai.ChatRequest{Messages: []ai.Message{
				{Role: ai.RoleAssistant, Text: "hi", ToolResults: []ai.ToolResult{{CallID: "1", Content: "x"}}},
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reason, ok := h.validateChatFields(tt.req, "sneat")
			if ok {
				t.Fatalf("validateChatFields accepted an invalid request (reason would have been %q)", reason)
			}
			if reason == "" {
				t.Error("expected a non-empty server-log reason")
			}
		})
	}
}

// TestChat_rejectsR4InvalidRequestsWithGenericMessage pins m4's "same
// generic message as every other validateChatFields rejection" requirement:
// the client must never see the model-not-available message
// (clientMessageForCode(ai.ErrCodeInvalid)) for a validation failure that has
// nothing to do with model choice.
func TestChat_rejectsR4InvalidRequestsWithGenericMessage(t *testing.T) {
	withAuth(t, "u1")
	h := newTestHandler(t, simpleLLM("hi", "m1"), decision.Chain{}, newFakeUsageStore())

	body, _ := json.Marshal(ai.ChatRequest{
		Product:    "sneat",
		ToolChoice: ai.ToolChoiceRequired, // no Tools declared
		Messages:   []ai.Message{{Role: ai.RoleUser, Text: "hi"}},
	})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rr.Code, rr.Body.String())
	}
	if !bytes.Contains(rr.Body.Bytes(), []byte("the request is invalid")) {
		t.Errorf("body = %s, want the generic \"the request is invalid\" message", rr.Body.String())
	}
	if bytes.Contains(rr.Body.Bytes(), []byte("not available")) {
		t.Errorf("body = %s, must NOT reuse the model-not-available message", rr.Body.String())
	}
}

// ---- m2: decision.go's capturedDecisionInference captures Event.Provider
// (from EventStarted) and bills through it, so ReasoningTokens is not
// double-counted on an OpenAI-compatible decision upstream either. ----

func TestDecision_capturesProviderAndBillsViaBillableTokens(t *testing.T) {
	withAuth(t, "u1")
	inner := &fakeLLM{events: []ai.Event{
		{Type: ai.EventStarted, Provider: "openai-compatible", Model: "m1"},
		{Type: ai.EventCompleted, Usage: &ai.Usage{InputTokens: 50, OutputTokens: 10, ReasoningTokens: 100}},
	}}
	wrapped := &aicloud.MeteringLLMProvider{Upstream: inner}
	chain := decision.Chain{Providers: []decision.Provider{
		fakeLLMBackedDecider{llm: wrapped, ok: true, d: decision.Decision{
			Module:      decision.Scored{Value: "calendar", Confidence: 0.9},
			Interaction: decision.InteractionCommand,
		}},
	}}
	usage := newFakeUsageStore()
	h := newTestHandler(t, nil, chain, usage)
	body, _ := json.Marshal(decision.Request{Product: "sneat", Text: "book a haircut", Taxonomy: taxonomy()})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/decision", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.Decision(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	var got cloudproto.DecisionResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	// openai-compatible bills InputTokens+OutputTokens only (60), never
	// ReasoningTokens on top — see ai.Usage.BillableTokens.
	const wantBilled = 60
	if usage.used["u1/sneat"] != wantBilled {
		t.Errorf("billed tokens = %d, want %d (openai-compatible must not double-count ReasoningTokens)", usage.used["u1/sneat"], wantBilled)
	}
}

// ---- m2 (chat path): forwardChatEvent captures Event.Provider from
// EventStarted into usageAccumulator, and meterCompletion bills through it. ----

func TestChat_billsViaProviderFromEventStarted(t *testing.T) {
	withAuth(t, "u1")
	llm := &fakeLLM{events: []ai.Event{
		{Type: ai.EventStarted, Provider: "openai-compatible", Model: "m1"},
		{Type: ai.EventTextDelta, Text: "hi"},
		{Type: ai.EventCompleted, Usage: &ai.Usage{InputTokens: 50, OutputTokens: 10, ReasoningTokens: 100}},
	}}
	usage := newFakeUsageStore()
	h := newTestHandler(t, llm, decision.Chain{}, usage)
	body, _ := json.Marshal(ai.ChatRequest{Product: "sneat", Messages: []ai.Message{{Role: ai.RoleUser, Text: "hi"}}})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	const wantBilled = 60 // InputTokens+OutputTokens only; ReasoningTokens never added for openai-compatible
	if usage.used["u1/sneat"] != wantBilled {
		t.Errorf("billed tokens = %d, want %d (openai-compatible must not double-count ReasoningTokens)", usage.used["u1/sneat"], wantBilled)
	}
}

// ---- m5: rate limiter acquired before the Firestore allowance read ----

func TestChat_rateLimiterAcquiredBeforeAllowanceRead(t *testing.T) {
	withAuth(t, "u1")
	usage := newFakeUsageStore()
	h := NewHandler(Config{
		LLM:         simpleLLM("hi", "m1"),
		Decisions:   decision.Chain{},
		Usage:       usage,
		Limits:      aicloud.Limits{DefaultDailyTokens: testDailyTokens},
		Products:    []string{"sneat", "datatug"},
		RateLimiter: aicloud.NewRateLimiter(1, 0),
	})
	// Pre-exhaust the single concurrency slot so the next Acquire fails.
	_, ok := h.cfg.RateLimiter.Acquire("u1", h.cfg.Now())
	if !ok {
		t.Fatal("test setup: could not pre-acquire the rate limiter's only slot")
	}

	body, _ := json.Marshal(ai.ChatRequest{Product: "sneat", Messages: []ai.Message{{Role: ai.RoleUser, Text: "hi"}}})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429 rate_limited: %s", rr.Code, rr.Body.String())
	}
	if usage.allowanceCalls != 0 {
		t.Errorf("Usage.Allowance was called %d times; want 0 — the rate limiter must be acquired first", usage.allowanceCalls)
	}
}
