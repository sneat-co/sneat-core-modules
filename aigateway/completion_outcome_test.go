package aigateway

import (
	"encoding/json/v2"
	"errors"
	"math"
	"reflect"
	"testing"
)

func TestCompletionOutcomeCacheDelivery(t *testing.T) {
	_, tariff := boundedFixture(t, ProviderAnthropic)
	// Older hosts omit CacheWrite; aggregate usage can still be complete. Missing
	// detail must stay unknown and use the maximum TTL rate, not invented zero.
	var legacy CompletionOutcome
	if e := json.Unmarshal([]byte(`{"Response":{"UsageKnown":true,"Usage":{"InputTokens":10,"CacheWriteInputTokens":10}},"Dispatch":"response-received"}`), &legacy); e != nil {
		t.Fatal(e)
	}
	if legacy.CacheWrite.Known || !legacy.Response.UsageKnown {
		t.Fatal(legacy)
	}
	estimate, e := EstimateUsageAtTariff(tariff, legacy.Response.Usage, legacy.Response.UsageKnown, legacy.CacheWrite)
	if e != nil || estimate.Basis != UsageCacheUpperBound || estimate.Cost.MicroUSD != 20 {
		t.Fatal(estimate, e)
	}

	for _, test := range []struct {
		name  string
		out   CompletionOutcome
		valid bool
	}{
		{"zero", CompletionOutcome{}, false},
		{"explicit-zero", CompletionOutcome{Response: Response{UsageKnown: true}, CacheWrite: CacheWriteBreakdown{Known: true}}, true},
		{"mixed-ttl", CompletionOutcome{Response: Response{UsageKnown: true, Usage: Usage{InputTokens: 10, CacheWriteInputTokens: 10}}, CacheWrite: CacheWriteBreakdown{true, 4, 6}}, true},
		{"partial-detail", CompletionOutcome{Response: Response{UsageKnown: true, Usage: Usage{InputTokens: 10, CacheWriteInputTokens: 10}}, CacheWrite: CacheWriteBreakdown{false, 4, 0}}, false},
		{"negative-detail", CompletionOutcome{Response: Response{UsageKnown: true}, CacheWrite: CacheWriteBreakdown{true, -1, 0}}, false},
		{"overflow-partition", CompletionOutcome{Response: Response{UsageKnown: true, Usage: Usage{InputTokens: math.MaxInt64, CacheWriteInputTokens: math.MaxInt64}}, CacheWrite: CacheWriteBreakdown{true, math.MaxInt64, math.MaxInt64}}, false},
		{"detail-without-aggregate", CompletionOutcome{CacheWrite: CacheWriteBreakdown{true, 4, 6}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw, e := json.Marshal(test.out)
			if e != nil {
				t.Fatal(e)
			}
			var decoded CompletionOutcome
			if e = json.Unmarshal(raw, &decoded); e != nil {
				t.Fatal(e)
			}
			if !reflect.DeepEqual(test.out, decoded) {
				t.Fatalf("evidence changed: before=%+v after=%+v", test.out, decoded)
			}
			// Transport evidence and raw observed invalid counts survive delivery, but
			// invalid detail never establishes an estimate or upgrades usage presence.
			result, e := EstimateUsageAtTariff(tariff, decoded.Response.Usage, decoded.Response.UsageKnown, decoded.CacheWrite)
			if test.valid {
				if e != nil || result.Cost.Kind != CostEstimate {
					t.Fatal(result, e)
				}
			} else if !errors.Is(e, ErrInvalidUsage) || result.Cost.Kind != CostUnknown {
				t.Fatal(result, e)
			}
		})
	}
}
