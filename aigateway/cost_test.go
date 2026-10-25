package aigateway

import (
	"context"
	"math"
	"testing"
)

func TestEstimateCost(t *testing.T) {
	for _, tc := range []struct {
		name     string
		p        ProviderID
		model    string
		u        Usage
		kind     CostKind
		value    int64
		revision string
	}{
		{"peak", ProviderDeepSeek, "deepseek-flash", Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000, CacheReadInputTokens: 500_000}, CostEstimate, 1_353_000, DeepSeekFlashPeakTariff},
		{"round up", ProviderDeepSeek, "deepseek-flash", Usage{InputTokens: 1, CacheReadInputTokens: 1}, CostEstimate, 1, DeepSeekFlashPeakTariff},
		{"zero estimate", ProviderDeepSeek, "deepseek-flash", Usage{}, CostEstimate, 0, DeepSeekFlashPeakTariff},
		{"haiku", ProviderAnthropic, "claude-haiku-4-5", Usage{InputTokens: 100, OutputTokens: 10}, CostEstimate, 150, AnthropicListTariff},
		{"unknown model", ProviderDeepSeek, "future", Usage{}, CostUnknown, 0, ""},
		{"wrong provider", ProviderDeepSeek, "claude-haiku-4-5", Usage{}, CostUnknown, 0, ""},
		{"unknown provider", "proxy", "deepseek-flash", Usage{}, CostUnknown, 0, ""},
		{"unknown anthropic", ProviderAnthropic, "future", Usage{}, CostUnknown, 0, ""},
		{"unknown cache tariff", ProviderAnthropic, "claude-haiku-4-5", Usage{InputTokens: 10, CacheReadInputTokens: 2}, CostUnknown, 0, ""},
		{"unknown cache write", ProviderAnthropic, "claude-haiku-4-5", Usage{InputTokens: 10, CacheWriteInputTokens: 2}, CostUnknown, 0, ""},
		{"negative input", ProviderDeepSeek, "deepseek-flash", Usage{InputTokens: -1}, CostUnknown, 0, ""},
		{"negative output", ProviderDeepSeek, "deepseek-flash", Usage{OutputTokens: -1}, CostUnknown, 0, ""},
		{"negative cache", ProviderDeepSeek, "deepseek-flash", Usage{CacheReadInputTokens: -1}, CostUnknown, 0, ""},
		{"negative write", ProviderDeepSeek, "deepseek-flash", Usage{CacheWriteInputTokens: -1}, CostUnknown, 0, ""},
		{"cache exceeds input", ProviderDeepSeek, "deepseek-flash", Usage{InputTokens: 1, CacheReadInputTokens: 2}, CostUnknown, 0, ""},
		{"cache sum exceeds input", ProviderDeepSeek, "deepseek-flash", Usage{InputTokens: 2, CacheReadInputTokens: 1, CacheWriteInputTokens: 2}, CostUnknown, 0, ""},
		{"deepseek overflow", ProviderDeepSeek, "deepseek-flash", Usage{OutputTokens: math.MaxInt64}, CostUnknown, 0, ""},
		{"anthropic overflow", ProviderAnthropic, "claude-opus-4", Usage{OutputTokens: math.MaxInt64}, CostUnknown, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := EstimateCost(tc.p, tc.model, tc.u)
			if got.Kind != tc.kind || got.MicroUSD != tc.value || got.TariffRevision != tc.revision {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestInferenceAttributionMerge(t *testing.T) {
	base := InferenceAttribution{AccountID: "account", AppID: "app", ConversationID: "conversation", TurnID: "turn", OperationID: "operation", AttemptID: "attempt", ResourceType: "type", ResourceID: "resource"}
	ctx := WithAttribution(context.Background(), Attribution{Resource: base})
	if got := ResolveAttribution(ctx, Request{}).Resource; got != base {
		t.Fatal(got)
	}
	explicit := InferenceAttribution{AccountID: "new-account", AppID: "new-app", ConversationID: "new-conversation", TurnID: "new-turn", OperationID: "new-operation", AttemptID: "new-attempt", ResourceType: "new-type", ResourceID: "new-resource"}
	if got := ResolveAttribution(ctx, Request{Resource: explicit}).Resource; got != explicit {
		t.Fatal(got)
	}
}
