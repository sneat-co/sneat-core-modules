package aigateway

import "math/big"

// CostKind distinguishes invoice evidence, tariff estimates, and no known price.
type CostKind string

const (
	CostUnknown  CostKind = "unknown"
	CostEstimate CostKind = "estimate"
	CostActual   CostKind = "actual"
)

// Cost never treats a missing price as a proven zero. Actual is reserved for
// owning billing reconciliation with provider evidence, never the price table.
type Cost struct {
	Kind           CostKind `json:"kind" firestore:"kind"`
	TariffRevision string   `json:"tariffRevision,omitempty" firestore:"tariffRevision,omitempty"`
	MicroUSD       int64    `json:"microUSD" firestore:"microUSD"`
}

// DeepSeekFlashPeakTariff is a conservative peak estimate, irrespective of UTC
// off-peak discounts (half price). Source, checked 2026-10-25:
// https://api-docs.deepseek.com/quick_start/pricing/
// Per 1M: cache-miss $0.30, cache-hit $0.006, output $1.20. It is not a bill.
const DeepSeekFlashPeakTariff = "deepseek-flash-2026-10-25-peak"
const AnthropicListTariff = "anthropic-legacy-list-2026-10-25"

// EstimateCost prices normalized usage, rounding UP to the nearest micro-USD.
// Invalid/overflowed usage and unknown providers/models fail closed to unknown.
func EstimateCost(provider ProviderID, model string, u Usage) Cost {
	unknown := Cost{Kind: CostUnknown}
	if u.InputTokens < 0 || u.OutputTokens < 0 || u.CacheReadInputTokens < 0 || u.CacheWriteInputTokens < 0 || u.CacheReadInputTokens > u.InputTokens || u.CacheWriteInputTokens > u.InputTokens-u.CacheReadInputTokens {
		return unknown
	}
	if provider == ProviderDeepSeek && model == "deepseek-flash" {
		// DeepSeek has no cache-write charge; count uncached input at peak miss rate.
		miss := u.InputTokens - u.CacheReadInputTokens
		total := new(big.Int).Mul(big.NewInt(miss), big.NewInt(300))
		total.Add(total, new(big.Int).Mul(big.NewInt(u.CacheReadInputTokens), big.NewInt(6)))
		total.Add(total, new(big.Int).Mul(big.NewInt(u.OutputTokens), big.NewInt(1200)))
		total.Add(total, big.NewInt(999))
		total.Div(total, big.NewInt(1000))
		if !total.IsInt64() {
			return unknown
		}
		return Cost{Kind: CostEstimate, TariffRevision: DeepSeekFlashPeakTariff, MicroUSD: total.Int64()}
	}
	if provider == ProviderAnthropic {
		p, ok := priceFor(model)
		// Cache writes depend on TTL. The legacy table contains no cache tariff.
		if !ok || u.CacheReadInputTokens != 0 || u.CacheWriteInputTokens != 0 {
			return unknown
		}
		total := new(big.Int).Mul(big.NewInt(u.InputTokens), big.NewInt(p.inputMicroUSDPerToken))
		total.Add(total, new(big.Int).Mul(big.NewInt(u.OutputTokens), big.NewInt(p.outputMicroUSDPerToken)))
		if !total.IsInt64() {
			return unknown
		}
		return Cost{Kind: CostEstimate, TariffRevision: AnthropicListTariff, MicroUSD: total.Int64()}
	}
	return unknown
}
