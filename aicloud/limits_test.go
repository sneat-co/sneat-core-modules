// Copyright 2026 Sneat.app

package aicloud

import "testing"

func TestLimits_DailyTokensFor(t *testing.T) {
	tests := []struct {
		name    string
		limits  Limits
		product string
		want    int64
	}{
		{"zero value uses package default", Limits{}, "sneat", DefaultDailyTokens},
		{"DefaultDailyTokens override", Limits{DefaultDailyTokens: 1000}, "sneat", 1000},
		{"per-product override wins", Limits{DefaultDailyTokens: 1000, PerProductDailyTokens: map[string]int64{"datatug": 5000}}, "datatug", 5000},
		{"per-product miss falls back to default", Limits{DefaultDailyTokens: 1000, PerProductDailyTokens: map[string]int64{"datatug": 5000}}, "sneat", 1000},
		{"zero per-product override is ignored", Limits{DefaultDailyTokens: 1000, PerProductDailyTokens: map[string]int64{"sneat": 0}}, "sneat", 1000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.limits.DailyTokensFor(tt.product); got != tt.want {
				t.Errorf("DailyTokensFor(%q) = %d, want %d", tt.product, got, tt.want)
			}
		})
	}
}

func TestLimits_ReasoningAllowed(t *testing.T) {
	tests := []struct {
		name    string
		limits  Limits
		product string
		level   string
		want    bool
	}{
		{"empty level always allowed", Limits{}, "sneat", "", true},
		{"unconfigured product allows low", Limits{}, "sneat", "low", true},
		{"unconfigured product allows medium", Limits{}, "sneat", "medium", true},
		{"unconfigured product allows high", Limits{}, "sneat", "high", true},
		{
			"configured product allows listed level",
			Limits{PerProductReasoning: map[string][]string{"sneat": {"low"}}}, "sneat", "low", true,
		},
		{
			"configured product rejects unlisted level",
			Limits{PerProductReasoning: map[string][]string{"sneat": {"low"}}}, "sneat", "high", false,
		},
		{
			"a different product's config doesn't affect this one",
			Limits{PerProductReasoning: map[string][]string{"datatug": {"low"}}}, "sneat", "high", true,
		},
		{
			"explicit empty allowlist denies every level",
			Limits{PerProductReasoning: map[string][]string{"sneat": {}}}, "sneat", "low", false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.limits.ReasoningAllowed(tt.product, tt.level); got != tt.want {
				t.Errorf("ReasoningAllowed(%q, %q) = %v, want %v", tt.product, tt.level, got, tt.want)
			}
		})
	}
}

func TestLimits_GlobalDailyTokensFor(t *testing.T) {
	l := Limits{PerProductGlobalDailyTokens: map[string]int64{"datatug-demo": 2_000_000, "negative": -5}}
	tests := []struct {
		product string
		want    int64
	}{
		{"datatug-demo", 2_000_000},
		{"sneat", 0},    // no ceiling unless named
		{"negative", 0}, // a nonsense value is no ceiling, not a negative one
	}
	for _, tt := range tests {
		if got := l.GlobalDailyTokensFor(tt.product); got != tt.want {
			t.Errorf("GlobalDailyTokensFor(%q) = %d, want %d", tt.product, got, tt.want)
		}
	}
	if got := (Limits{}).GlobalDailyTokensFor("datatug-demo"); got != 0 {
		t.Errorf("zero Limits has no global ceiling, got %d", got)
	}
	// The per-caller allowance is unaffected by a global ceiling.
	if got := l.DailyTokensFor("datatug-demo"); got != DefaultDailyTokens {
		t.Errorf("DailyTokensFor = %d", got)
	}
}

func TestGlobalAllowanceUserID_isReserved(t *testing.T) {
	if GlobalAllowanceUserID != "_all" {
		t.Errorf("the reserved allowance document id changed: %q", GlobalAllowanceUserID)
	}
}

func TestLimits_DecisionCallEstimateFor(t *testing.T) {
	l := Limits{DecisionCallEstimateTokens: 700, PerProductDecisionCallEstimate: map[string]int64{"datatug-demo": 300, "zero": 0, "neg": -1}}
	tests := []struct {
		l       Limits
		product string
		want    int64
	}{
		{Limits{}, "sneat", DefaultDecisionCallEstimateTokens}, // never zero
		{l, "datatug-demo", 300},
		{l, "sneat", 700},
		{l, "zero", 700},
		{l, "neg", 700},
		{Limits{PerProductDecisionCallEstimate: map[string]int64{"a": 5}}, "b", DefaultDecisionCallEstimateTokens},
	}
	for _, tt := range tests {
		if got := tt.l.DecisionCallEstimateFor(tt.product); got != tt.want {
			t.Errorf("DecisionCallEstimateFor(%q) = %d, want %d", tt.product, got, tt.want)
		}
	}
	if DefaultDecisionCallEstimateTokens <= 0 {
		t.Error("the default estimate must be non-zero")
	}
}
