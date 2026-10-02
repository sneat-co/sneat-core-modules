// Copyright 2026 Sneat.app

package aicloud

// DefaultDailyTokens is the free daily token allowance applied when Limits
// has neither a product-specific nor a default override configured.
const DefaultDailyTokens int64 = 200_000

// DefaultDecisionCallEstimateTokens is what one decision-engine call is assumed
// to cost when Limits names no estimate: the typical Jev call (a taxonomy of a
// few dozen options plus the question) is a few hundred input tokens, so this
// errs on the high side. It is used to reserve spend before an engine runs and to
// charge an engine that reports no usage; see Limits.DecisionCallEstimateFor.
const DefaultDecisionCallEstimateTokens int64 = 1_000

// Decision-call estimates scale with the request. A decision engine bills about
// one token per DecisionBytesPerToken bytes of what it is sent (the taxonomy, the
// question and the context), plus DecisionCallOverheadTokens for its fixed prompt
// and answer, so a large request cannot reserve or be charged a flat estimate.
const (
	DecisionBytesPerToken      = 4
	DecisionCallOverheadTokens = 500
)

// DefaultNonAccountRequestBytes is the largest decision request body a non-account
// principal may send when Limits names no maximum: 16 KB, a taxonomy of a few
// hundred options. Larger bodies are refused with 413 before anything is spent.
const DefaultNonAccountRequestBytes int64 = 16 * 1024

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
	// PerProductGlobalDailyTokens is a ceiling on what ALL callers of a product
	// may consume together in one UTC day (a spending cap, for example on an
	// anonymous demo). A product not named here has no global ceiling. It is
	// enforced against the reserved GlobalAllowanceUserID allowance document, in
	// addition to the per-caller allowance. The check precedes the call and the
	// metering follows it, so concurrent calls can overshoot by what is in flight.
	PerProductGlobalDailyTokens map[string]int64
	// DecisionCallEstimateTokens overrides DefaultDecisionCallEstimateTokens for
	// any product not named in PerProductDecisionCallEstimate. Zero means "use
	// the package default".
	DecisionCallEstimateTokens int64
	// PerProductDecisionCallEstimate overrides the estimate for named products.
	PerProductDecisionCallEstimate map[string]int64
	// NonAccountRequestBytes overrides DefaultNonAccountRequestBytes (the largest
	// decision request body a non-account principal may send) for any product not
	// named in PerProductNonAccountRequestBytes. Zero means "use the package default".
	NonAccountRequestBytes int64
	// PerProductNonAccountRequestBytes overrides it for named products.
	PerProductNonAccountRequestBytes map[string]int64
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

// GlobalDailyTokensFor returns the ceiling on all callers of product together,
// or 0 when the product has none.
func (l Limits) GlobalDailyTokensFor(product string) int64 {
	return max(l.PerProductGlobalDailyTokens[product], 0)
}

// DecisionCallEstimateFor returns the tokens one decision-engine call of product
// is assumed to cost: reserved against the global ceiling before the engine runs
// (then settled to the real usage), and charged when an engine ran but reported
// no usage, so that a silent engine can never bypass a cap. Never zero.
func (l Limits) DecisionCallEstimateFor(product string) int64 {
	if v, ok := l.PerProductDecisionCallEstimate[product]; ok && v > 0 {
		return v
	}
	if l.DecisionCallEstimateTokens > 0 {
		return l.DecisionCallEstimateTokens
	}
	return DefaultDecisionCallEstimateTokens
}

// DecisionCallEstimateForRequest is DecisionCallEstimateFor scaled to a request of
// requestBytes: the larger of the configured estimate and what the request itself
// would cost (requestBytes / DecisionBytesPerToken rounded up, plus
// DecisionCallOverheadTokens). It is what is reserved before an engine runs and
// charged when an engine reports no usage.
func (l Limits) DecisionCallEstimateForRequest(product string, requestBytes int) int64 {
	scaled := (int64(max(requestBytes, 0))+DecisionBytesPerToken-1)/DecisionBytesPerToken + DecisionCallOverheadTokens
	return max(l.DecisionCallEstimateFor(product), scaled)
}

// NonAccountRequestBytesFor returns the largest decision request body a
// non-account principal may send for product.
func (l Limits) NonAccountRequestBytesFor(product string) int64 {
	if v, ok := l.PerProductNonAccountRequestBytes[product]; ok && v > 0 {
		return v
	}
	if l.NonAccountRequestBytes > 0 {
		return l.NonAccountRequestBytes
	}
	return DefaultNonAccountRequestBytes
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
