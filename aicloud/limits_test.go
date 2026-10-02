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

func TestLimits_DecisionCallEstimateForRequest(t *testing.T) {
	l := Limits{DecisionCallEstimateTokens: 1000}
	tests := []struct {
		bytes int
		want  int64
	}{
		{0, 1000},                // the configured estimate is the floor
		{400, 1000},              // 100 + 500 = 600 < 1000
		{2_000, 1000},            // 500 + 500 = 1000
		{2_001, 1001},            // rounded up: 501 + 500
		{16 * 1024, 4096 + 500},  // a full 16 KB request
		{64 * 1024, 16384 + 500}, // a 64 KB request reserves what it will cost
		{-5, 1000},               // nonsense is the floor
	}
	for _, tt := range tests {
		if got := l.DecisionCallEstimateForRequest("p", tt.bytes); got != tt.want {
			t.Errorf("bytes=%d: got %d, want %d", tt.bytes, got, tt.want)
		}
	}
	l.PerProductDecisionCallEstimate = map[string]int64{"big": 9000}
	if got := l.DecisionCallEstimateForRequest("big", 100); got != 9000 {
		t.Errorf("a per-product estimate is the floor too: %d", got)
	}
}

func TestLimits_NonAccountRequestBytesFor(t *testing.T) {
	l := Limits{NonAccountRequestBytes: 8192, PerProductNonAccountRequestBytes: map[string]int64{"demo": 4096, "zero": 0, "neg": -1}}
	for product, want := range map[string]int64{"demo": 4096, "other": 8192, "zero": 8192, "neg": 8192} {
		if got := l.NonAccountRequestBytesFor(product); got != want {
			t.Errorf("%s: got %d, want %d", product, got, want)
		}
	}
	if got := (Limits{}).NonAccountRequestBytesFor("p"); got != 16*1024 {
		t.Errorf("default = %d", got)
	}
	if DefaultNonAccountRequestBytes != 16*1024 {
		t.Error("the default maximum body for a non-account principal is 16 KB")
	}
}
