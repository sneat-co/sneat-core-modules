// Copyright 2026 Sneat.app

package api4aicloud

import (
	"fmt"

	"github.com/strongo/aichat/ai"
)

// Limits on the tool-calling and reasoning fields aichat's ChatRequest added
// (strongo/aichat PR #5). Per-tool/per-message shape is bounded here;
// maxChatBodyBytes bounds the whole request on the wire (m1: raised to 1MB
// so a conversation carrying stale ProviderState history the server strips
// — see stripStaleProviderState — can actually arrive; maxProviderStateBytesTotal
// below is checked AFTER stripping, so it is finally a real, reachable cap
// rather than one masked by an equal body cap).
const (
	// maxTools is the most tools a single request may declare.
	maxTools = 32
	// maxToolSchemaBytes bounds one Tool.Schema (the JSON Schema of its
	// arguments object).
	maxToolSchemaBytes = 8 * 1024
	// maxProviderStateBytesTotal bounds the sum of every Message.ProviderState
	// across the whole request, AFTER stripStaleProviderState has cleared
	// everything but the current turn's replay data — it is opaque,
	// provider-specific replay content (e.g. Anthropic extended-thinking
	// blocks) that a client echoes back unmodified, not something this
	// service should let grow unbounded.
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
// schema size, non-empty/unique names), ToolChoice (a known constant, or a
// declared tool name — and "required"/a name require at least one declared
// tool), Reasoning (a known level, gated by the host's per-product policy —
// see aicloud.Limits.ReasoningAllowed), ToolCalls/ToolResults role
// placement, and Message.ProviderState (assistant-only, bounded total
// size — call this AFTER stripStaleProviderState, not before, so the cap is
// checked against what actually reaches upstream). It returns the real
// reason for server logs (m6: never sent to the client) and ok=false on the
// first violation found; callers respond with a single fixed, generic
// message (M4/m4) — "the request is invalid" — regardless of which check
// failed, NOT clientMessageForCode(ai.ErrCodeInvalid) (that one is
// specifically "the requested model is not available", the wrong message
// for a validation failure unrelated to model choice).
func (h *Handler) validateChatFields(req ai.ChatRequest, product string) (invalidReason string, ok bool) {
	if len(req.Tools) > maxTools {
		return fmt.Sprintf("too many tools: %d > %d", len(req.Tools), maxTools), false
	}
	toolNames := make(map[string]bool, len(req.Tools))
	for _, t := range req.Tools {
		if t.Name == "" {
			return "a tool with an empty name was declared", false
		}
		if toolNames[t.Name] {
			return fmt.Sprintf("duplicate tool name %q", t.Name), false
		}
		if len(t.Schema) > maxToolSchemaBytes {
			return fmt.Sprintf("tool %q schema too large: %d > %d bytes", t.Name, len(t.Schema), maxToolSchemaBytes), false
		}
		toolNames[t.Name] = true
	}
	if req.ToolChoice != "" {
		switch req.ToolChoice {
		case ai.ToolChoiceAuto, ai.ToolChoiceNone:
			// fine, valid with or without declared tools
		case ai.ToolChoiceRequired:
			if len(req.Tools) == 0 {
				return `toolChoice "required" with no tools declared`, false
			}
		default:
			if len(req.Tools) == 0 {
				return fmt.Sprintf("toolChoice %q with no tools declared", req.ToolChoice), false
			}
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
		if len(m.ToolCalls) > 0 && m.Role != ai.RoleAssistant {
			return fmt.Sprintf("messages[%d]: toolCalls is only valid on an assistant message (role=%q)", i, m.Role), false
		}
		if len(m.ToolResults) > 0 && m.Role != ai.RoleTool {
			return fmt.Sprintf("messages[%d]: toolResults is only valid on a tool message (role=%q)", i, m.Role), false
		}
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

// stripStaleProviderState clears Message.ProviderState on every assistant
// message BEFORE the last user message carrying text — the aichat contract
// (N2) only requires a client to replay ProviderState for the turn(s)
// leading directly into the CURRENT continuation; once the conversation has
// moved on to a new user message, earlier thinking/redacted-thinking blocks
// are stale weight a client may still be echoing back (m1) and this service
// has no reason to forward upstream. It returns a new slice; req.Messages
// itself is never mutated in place.
//
// A request with no user-text message (or ProviderState only after the last
// one) is returned unchanged — there is nothing stale to strip.
func stripStaleProviderState(messages []ai.Message) []ai.Message {
	lastUserText := -1
	for i, m := range messages {
		if m.Role == ai.RoleUser && m.Text != "" {
			lastUserText = i
		}
	}
	if lastUserText <= 0 {
		return messages // no user message, or it's the very first — nothing precedes it to strip
	}
	hasStaleState := false
	for _, m := range messages[:lastUserText] {
		if m.Role == ai.RoleAssistant && len(m.ProviderState) > 0 {
			hasStaleState = true
			break
		}
	}
	if !hasStaleState {
		return messages
	}
	out := make([]ai.Message, len(messages))
	copy(out, messages)
	for i := range out[:lastUserText] {
		if out[i].Role == ai.RoleAssistant && len(out[i].ProviderState) > 0 {
			stripped := out[i]
			stripped.ProviderState = nil
			out[i] = stripped
		}
	}
	return out
}
