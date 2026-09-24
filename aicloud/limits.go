// Copyright 2026 Sneat.app

package aicloud

// DefaultDailyTokens is the free daily token allowance applied when Limits
// has neither a product-specific nor a default override configured.
const DefaultDailyTokens int64 = 200_000

// Limits is the free-tier daily token allowance and feature-gating policy.
// It is structured so paid plans and product-specific limits plug in later
// without changing callers: DailyTokensFor/ReasoningAllowed are the lookups
// every caller uses.
type Limits struct {
	// DefaultDailyTokens overrides the package DefaultDailyTokens for any
	// product not named in PerProductDailyTokens. Zero means "use the
	// package default".
	DefaultDailyTokens int64
	// PerProductDailyTokens overrides DefaultDailyTokens for named products.
	PerProductDailyTokens map[string]int64
	// PerProductReasoning gates ChatRequest.Reasoning per product: the
	// allowed subset of ai.ReasoningLow/Medium/High. A product not named
	// here — the common case — allows all three; this is deliberately
	// permissive by default (the founder's "default allow all three but
	// configurable" ruling for strongo/aichat PR #5's Reasoning field). An
	// empty (non-nil) slice for a product means "no reasoning levels at
	// all" — an explicit, deliberate deny, not the same as "unconfigured".
	PerProductReasoning map[string][]string
}

// DailyTokensFor returns the daily token allowance for product.
func (l Limits) DailyTokensFor(product string) int64 {
	if l.PerProductDailyTokens != nil {
		if v, ok := l.PerProductDailyTokens[product]; ok && v > 0 {
			return v
		}
	}
	if l.DefaultDailyTokens > 0 {
		return l.DefaultDailyTokens
	}
	return DefaultDailyTokens
}

// ReasoningAllowed reports whether product may request the given
// ai.ChatRequest.Reasoning level. level == "" (no reasoning requested) is
// always allowed, regardless of configuration — there is nothing to gate.
func (l Limits) ReasoningAllowed(product, level string) bool {
	if level == "" {
		return true
	}
	allowed, configured := l.PerProductReasoning[product]
	if !configured {
		return true // default: allow low/medium/high for every product
	}
	for _, a := range allowed {
		if a == level {
			return true
		}
	}
	return false
}
