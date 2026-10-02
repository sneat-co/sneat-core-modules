// Copyright 2026 Sneat.app

package dbo4aicloud

import (
	"testing"
	"time"
)

func validCacheDbo() *DecisionCacheDbo {
	now := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	return &DecisionCacheDbo{Product: "datatug-demo", Engine: "jev", Model: "jev-1.13.0", Decision: `{"module":{"value":"m","confidence":1}}`, CreatedAt: now, LastHitAt: now, ExpiresAt: now.Add(time.Hour)}
}

// dalgo2memory never calls Validate, so the record's own rules are pinned here.
func TestDecisionCacheDbo_Validate(t *testing.T) {
	if err := validCacheDbo().Validate(); err != nil {
		t.Fatalf("valid record should pass: %v", err)
	}
	tests := map[string]func(*DecisionCacheDbo){
		"missing product":  func(v *DecisionCacheDbo) { v.Product = " " },
		"missing engine":   func(v *DecisionCacheDbo) { v.Engine = "" },
		"missing decision": func(v *DecisionCacheDbo) { v.Decision = "" },
		"missing expiry":   func(v *DecisionCacheDbo) { v.ExpiresAt = time.Time{} },
		"negative hits":    func(v *DecisionCacheDbo) { v.HitCount = -1 },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			v := validCacheDbo()
			mutate(v)
			if err := v.Validate(); err == nil {
				t.Error("expected an error")
			}
		})
	}
}

func TestDecisionCacheCollection(t *testing.T) {
	if DecisionCacheCollection != "aiCloudDecisionCache" {
		t.Errorf("collection = %q", DecisionCacheCollection)
	}
}
