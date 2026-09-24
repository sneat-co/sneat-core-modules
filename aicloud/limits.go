// Copyright 2026 Sneat.app

package aicloud

// DefaultDailyTokens is the free daily token allowance applied when Limits
// has neither a product-specific nor a default override configured.
const DefaultDailyTokens int64 = 200_000

// Limits is the free-tier daily token allowance policy. It is structured so
// paid plans and product-specific limits plug in later without changing
// callers: DailyTokensFor is the single lookup every caller uses.
type Limits struct {
	// DefaultDailyTokens overrides the package DefaultDailyTokens for any
	// product not named in PerProductDailyTokens. Zero means "use the
	// package default".
	DefaultDailyTokens int64
	// PerProductDailyTokens overrides DefaultDailyTokens for named products.
	PerProductDailyTokens map[string]int64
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
