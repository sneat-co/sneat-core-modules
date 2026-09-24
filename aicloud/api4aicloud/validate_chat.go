// Copyright 2026 Sneat.app

package api4aicloud

import (
	"fmt"

	"github.com/strongo/aichat/ai"
)

// Limits on the tool-calling and reasoning fields aichat's ChatRequest added
// (strongo/aichat PR #5). These are deliberately generous but finite: a
// request is JSON already bounded by maxChatBodyBytes (256KB), so most of
// what matters here is per-item shape, not aggregate size — the body cap
// already bounds the aggregate.
const (
	// maxTools is the most tools a single request may declare.
	maxTools = 32
	// maxToolSchemaBytes bounds one Tool.Schema (the JSON Schema of its
	// arguments object).
	maxToolSchemaBytes = 8 * 1024
	// maxProviderStateBytesTotal bounds the sum of every Message.ProviderState
	// across the whole request — it is opaque, provider-specific replay data
	// (e.g. Anthropic extended-thinking blocks) that a client echoes back
	// unmodified, not something this service should let grow unbounded.
	maxProviderStateBytesTotal = 256 * 1024
)

// validReasoningLevels are the values ai.ChatRequest.Reasoning accepts
// besides "" (no reasoning requested, always allowed).
var validReasoningLevels = map[string]bool{
	ai.ReasoningLow:    true,
	ai.ReasoningMedium: true,
	ai.ReasoningHigh:   true,
}

// validateChatFields validates the tool-calling and reasoning fields a
// ChatRequest may carry (strongo/aichat PR #5): Tools (count, per-tool
// schema size), ToolChoice (a known constant or a declared tool name),
// Reasoning (a known level, gated by the host's per-product policy — see
// aicloud.Limits.ReasoningAllowed), and Message.ProviderState (assistant-only,
// bounded total size). It returns a generic, content-free *ai.Error (M4) on
// the first violation found; the real reason is for server logs, not the
// wire — callers pass the returned error straight to clientMessageForCode.
func (h *Handler) validateChatFields(req ai.ChatRequest, product string) (invalidReason string, ok bool) {
	if len(req.Tools) > maxTools {
		return fmt.Sprintf("too many tools: %d > %d", len(req.Tools), maxTools), false
	}
	toolNames := make(map[string]bool, len(req.Tools))
	for _, t := range req.Tools {
		if len(t.Schema) > maxToolSchemaBytes {
			return fmt.Sprintf("tool %q schema too large: %d > %d bytes", t.Name, len(t.Schema), maxToolSchemaBytes), false
		}
		toolNames[t.Name] = true
	}
	if req.ToolChoice != "" {
		switch req.ToolChoice {
		case ai.ToolChoiceAuto, ai.ToolChoiceNone, ai.ToolChoiceRequired:
			// fine
		default:
			if !toolNames[req.ToolChoice] {
				return fmt.Sprintf("toolChoice %q is not auto/none/required or a declared tool name", req.ToolChoice), false
			}
		}
	}
	if req.Reasoning != "" {
		if !validReasoningLevels[req.Reasoning] {
			return fmt.Sprintf("unknown reasoning level %q", req.Reasoning), false
		}
		if !h.cfg.Limits.ReasoningAllowed(product, req.Reasoning) {
			return fmt.Sprintf("reasoning level %q is not allowed for product %q", req.Reasoning, product), false
		}
	}
	var providerStateTotal int
	for i, m := range req.Messages {
		if len(m.ProviderState) == 0 {
			continue
		}
		if m.Role != ai.RoleAssistant {
			return fmt.Sprintf("messages[%d]: providerState is only valid on an assistant message (role=%q)", i, m.Role), false
		}
		providerStateTotal += len(m.ProviderState)
		if providerStateTotal > maxProviderStateBytesTotal {
			return fmt.Sprintf("total providerState too large: > %d bytes", maxProviderStateBytesTotal), false
		}
	}
	return "", true
}
