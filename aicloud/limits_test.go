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
