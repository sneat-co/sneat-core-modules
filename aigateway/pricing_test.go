package aigateway

import "testing"

func TestCostMicroUSD(t *testing.T) {
	cases := []struct {
		name  string
		model string
		usage Usage
		want  int64
	}{
		{"haiku exact", "claude-haiku-4-5-20251001", Usage{InputTokens: 1000, OutputTokens: 200}, 1000*1 + 200*5},
		{"sonnet", "claude-sonnet-4-6", Usage{InputTokens: 10, OutputTokens: 10}, 10*3 + 10*15},
		{"opus", "claude-opus-4-8", Usage{InputTokens: 4, OutputTokens: 2}, 4*5 + 2*25},
		{"fable", "claude-fable-5", Usage{InputTokens: 1, OutputTokens: 1}, 10 + 50},
		{"unknown model meters zero", "gpt-whatever", Usage{InputTokens: 999, OutputTokens: 999}, 0},
		{"zero usage", "claude-haiku-4-5", Usage{}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := CostMicroUSD(c.model, c.usage); got != c.want {
				t.Fatalf("CostMicroUSD(%q) = %d, want %d", c.model, got, c.want)
			}
		})
	}
}

func TestIsModelPriced(t *testing.T) {
	priced := []string{"claude-haiku-4-5", "claude-sonnet-4-6", "claude-opus-4-8", "claude-fable-5", "claude-mythos-5", "  claude-opus-4-7  "}
	for _, m := range priced {
		if !IsModelPriced(m) {
			t.Errorf("IsModelPriced(%q) = false, want true", m)
		}
	}
	unpriced := []string{"", "gpt-4", "claude-2", "gemini"}
	for _, m := range unpriced {
		if IsModelPriced(m) {
			t.Errorf("IsModelPriced(%q) = true, want false", m)
		}
	}
}
