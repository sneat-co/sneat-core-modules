// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"encoding/json"
	"iter"
	"strings"

	"github.com/strongo/aichat/ai"
)

// StructuredOutputCompatProvider wraps an ai.LLMProvider whose Chat
// Completions endpoint does not implement OpenAI's strict `json_schema`
// response_format -- DeepSeek's API is the motivating case (see
// api-docs.deepseek.com/guides/json_mode: it recognises only
// `{"type":"json_object"}`, so ai/openaicompat.Provider sending
// `{"type":"json_schema", ...}` whenever ai.ChatRequest.ResponseSchema is set
// would be rejected or ignored by that upstream).
//
// Rather than let ResponseSchema reach such an upstream, Stream moves it out
// of the structured-output channel and into a plain-text instruction appended
// to ChatRequest.System, then clears ResponseSchema/StrictSchema so the
// wrapped provider never attempts to force a response_format it does not
// support. The caller this exists for --
// github.com/strongo/aichat/ai/decision/llmdecider.Decider -- already
// tolerates a provider that never emits ai.EventStructured: it falls back to
// extracting a JSON object out of the plain-text response (see
// llmdecider.extractJSON), so the decision still parses so long as the model
// follows the appended instruction.
//
// This is a deliberate degrade-gracefully choice, not a full substitute for
// strict structured output: nothing here re-validates the model's JSON
// against the schema the way a provider's own strict mode would, so a
// non-compliant response still surfaces as llmdecider's own "malformed
// decision JSON" error rather than being caught earlier.
type StructuredOutputCompatProvider struct {
	Upstream ai.LLMProvider
}

// Name implements ai.LLMProvider.
func (p *StructuredOutputCompatProvider) Name() string { return p.Upstream.Name() }

// Stream implements ai.LLMProvider.
func (p *StructuredOutputCompatProvider) Stream(ctx context.Context, req ai.ChatRequest) iter.Seq2[ai.Event, error] {
	if len(req.ResponseSchema) > 0 {
		req.System = appendSchemaInstruction(req.System, req.ResponseSchema)
		req.ResponseSchema = nil
		req.StrictSchema = nil
	}
	return p.Upstream.Stream(ctx, req)
}

// appendSchemaInstruction renders schema as a plain-text instruction appended
// to system (blank-line separated when system is non-empty).
func appendSchemaInstruction(system string, schema json.RawMessage) string {
	var b strings.Builder
	b.WriteString(system)
	if b.Len() > 0 {
		b.WriteString("\n\n")
	}
	b.WriteString("Respond with ONLY a single JSON object -- no prose, no markdown code fences -- matching exactly this JSON Schema:\n")
	b.Write(schema)
	return b.String()
}
