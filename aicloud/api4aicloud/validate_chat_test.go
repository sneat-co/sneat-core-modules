// Copyright 2026 Sneat.app

package api4aicloud

import (
	"bytes"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/cloudproto"
	"github.com/strongo/aichat/ai/decision"
)

func baseChatRequest() ai.ChatRequest {
	return ai.ChatRequest{Messages: []ai.Message{{Role: ai.RoleUser, Text: "hi"}}}
}

func TestValidateChatFields_tooManyTools(t *testing.T) {
	h := NewHandler(Config{})
	req := baseChatRequest()
	for i := 0; i < maxTools+1; i++ {
		req.Tools = append(req.Tools, ai.Tool{Name: "t", Schema: jsonv1.RawMessage(`{}`)})
	}
	if _, ok := h.validateChatFields(req, "sneat"); ok {
		t.Fatal("expected rejection for too many tools")
	}
}

func TestValidateChatFields_toolSchemaTooLarge(t *testing.T) {
	h := NewHandler(Config{})
	req := baseChatRequest()
	big := `{"x":"` + strings.Repeat("a", maxToolSchemaBytes) + `"}`
	req.Tools = []ai.Tool{{Name: "big", Schema: jsonv1.RawMessage(big)}}
	if _, ok := h.validateChatFields(req, "sneat"); ok {
		t.Fatal("expected rejection for an oversized tool schema")
	}
}

func TestValidateChatFields_toolChoice(t *testing.T) {
	h := NewHandler(Config{})
	tools := []ai.Tool{{Name: "search", Schema: jsonv1.RawMessage(`{}`)}}

	tests := []struct {
		name       string
		toolChoice string
		wantOK     bool
	}{
		{"empty", "", true},
		{"auto", ai.ToolChoiceAuto, true},
		{"none", ai.ToolChoiceNone, true},
		{"required", ai.ToolChoiceRequired, true},
		{"declared tool name", "search", true},
		{"unknown tool name", "not-declared", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := baseChatRequest()
			req.Tools = tools
			req.ToolChoice = tt.toolChoice
			_, ok := h.validateChatFields(req, "sneat")
			if ok != tt.wantOK {
				t.Errorf("toolChoice=%q: ok=%v, want %v", tt.toolChoice, ok, tt.wantOK)
			}
		})
	}
}

func TestValidateChatFields_reasoning(t *testing.T) {
	tests := []struct {
		name      string
		limits    aicloud.Limits
		product   string
		reasoning string
		wantOK    bool
	}{
		{"empty always allowed", aicloud.Limits{}, "sneat", "", true},
		{"unconfigured product allows all levels", aicloud.Limits{}, "sneat", ai.ReasoningHigh, true},
		{"unknown level rejected", aicloud.Limits{}, "sneat", "extreme", false},
		{
			"configured product allows listed level", aicloud.Limits{
				PerProductReasoning: map[string][]string{"sneat": {ai.ReasoningLow, ai.ReasoningMedium}},
			}, "sneat", ai.ReasoningMedium, true,
		},
		{
			"configured product rejects unlisted level", aicloud.Limits{
				PerProductReasoning: map[string][]string{"sneat": {ai.ReasoningLow, ai.ReasoningMedium}},
			}, "sneat", ai.ReasoningHigh, false,
		},
		{
			"explicit empty allowlist denies everything", aicloud.Limits{
				PerProductReasoning: map[string][]string{"sneat": {}},
			}, "sneat", ai.ReasoningLow, false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := NewHandler(Config{Limits: tt.limits})
			req := baseChatRequest()
			req.Reasoning = tt.reasoning
			_, ok := h.validateChatFields(req, tt.product)
			if ok != tt.wantOK {
				t.Errorf("reasoning=%q: ok=%v, want %v", tt.reasoning, ok, tt.wantOK)
			}
		})
	}
}

func TestValidateChatFields_providerState(t *testing.T) {
	h := NewHandler(Config{})

	t.Run("assistant message allowed", func(t *testing.T) {
		req := baseChatRequest()
		req.Messages = append(req.Messages, ai.Message{Role: ai.RoleAssistant, Text: "ok", ProviderState: jsonv1.RawMessage(`{"k":"v"}`)})
		if _, ok := h.validateChatFields(req, "sneat"); !ok {
			t.Error("expected acceptance for providerState on an assistant message")
		}
	})

	t.Run("user message rejected", func(t *testing.T) {
		req := baseChatRequest()
		req.Messages = append(req.Messages, ai.Message{Role: ai.RoleUser, Text: "ok", ProviderState: jsonv1.RawMessage(`{"k":"v"}`)})
		if _, ok := h.validateChatFields(req, "sneat"); ok {
			t.Error("expected rejection for providerState on a non-assistant message")
		}
	})

	t.Run("tool message rejected", func(t *testing.T) {
		req := baseChatRequest()
		req.Messages = append(req.Messages, ai.Message{Role: ai.RoleTool, Text: "ok", ProviderState: jsonv1.RawMessage(`{"k":"v"}`)})
		if _, ok := h.validateChatFields(req, "sneat"); ok {
			t.Error("expected rejection for providerState on a tool message")
		}
	})

	t.Run("total too large", func(t *testing.T) {
		req := baseChatRequest()
		big := jsonv1.RawMessage(`"` + strings.Repeat("a", maxProviderStateBytesTotal+1) + `"`)
		req.Messages = append(req.Messages, ai.Message{Role: ai.RoleAssistant, Text: "ok", ProviderState: big})
		if _, ok := h.validateChatFields(req, "sneat"); ok {
			t.Error("expected rejection once total providerState exceeds the cap")
		}
	})
}

func TestChat_rejectsInvalidToolChoiceWithGenericMessage(t *testing.T) {
	withAuth(t, "u1")
	h := newTestHandler(t, simpleLLM("hi", "m1"), decision.Chain{}, newFakeUsageStore())
	body, _ := json.Marshal(ai.ChatRequest{
		Product:    "sneat",
		Messages:   []ai.Message{{Role: ai.RoleUser, Text: "hi"}},
		ToolChoice: "not-a-declared-tool",
	})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rr.Code, rr.Body.String())
	}
	var er cloudproto.ErrorResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &er); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if er.Error.Code != ai.ErrCodeInvalid || er.Error.Message != "the request is invalid" {
		t.Errorf("got %+v, want a generic invalid-request message (M4: no detail about ToolChoice leaked)", er.Error)
	}
}
