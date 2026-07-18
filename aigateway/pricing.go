package aigateway

import "strings"

// modelPrice is the per-token price in micro-USD (1e-6 USD). Anthropic list
// prices are whole dollars per 1M tokens, which are exact integers in
// micro-USD-per-token ($1 per 1M tokens = 1 µUSD/token), so cost is exact
// integer arithmetic with no rounding.
type modelPrice struct {
	inputMicroUSDPerToken  int64
	outputMicroUSDPerToken int64
}

// modelPrices is matched by model-ID prefix because IDs may carry a dated
// suffix (e.g. "claude-haiku-4-5-20251001"). Longest/most-specific prefixes
// first. Keep current with Anthropic list pricing; an unlisted model meters at
// zero cost until added (its usage is still recorded).
var modelPrices = []struct {
	prefix string
	price  modelPrice
}{
	{"claude-fable-5", modelPrice{inputMicroUSDPerToken: 10, outputMicroUSDPerToken: 50}},
	{"claude-mythos-5", modelPrice{inputMicroUSDPerToken: 10, outputMicroUSDPerToken: 50}},
	{"claude-opus-4", modelPrice{inputMicroUSDPerToken: 5, outputMicroUSDPerToken: 25}},
	{"claude-sonnet-4", modelPrice{inputMicroUSDPerToken: 3, outputMicroUSDPerToken: 15}},
	{"claude-haiku-4", modelPrice{inputMicroUSDPerToken: 1, outputMicroUSDPerToken: 5}},
}

// priceFor returns the per-token price for a model ID and whether it was found.
func priceFor(model string) (modelPrice, bool) {
	m := strings.TrimSpace(model)
	for _, e := range modelPrices {
		if strings.HasPrefix(m, e.prefix) {
			return e.price, true
		}
	}
	return modelPrice{}, false
}

// CostMicroUSD computes the micro-USD cost of usage for a model. An unknown
// model yields 0 — the usage is still recorded with its token counts and model
// so cost can be backfilled once the price table is updated.
func CostMicroUSD(model string, u Usage) int64 {
	p, _ := priceFor(model)
	return u.InputTokens*p.inputMicroUSDPerToken + u.OutputTokens*p.outputMicroUSDPerToken
}

// IsModelPriced reports whether the model has a known price entry. The host can
// log a warning when a served model is unpriced so the table stays current.
func IsModelPriced(model string) bool {
	_, ok := priceFor(model)
	return ok
}
