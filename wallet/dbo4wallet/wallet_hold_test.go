package dbo4wallet

import (
	"testing"
	"time"
)

func TestWalletHoldDbo_Validate(t *testing.T) {
	now := time.Now()
	valid := func() *WalletHoldDbo {
		h := &WalletHoldDbo{
			Scope:    "committedme",
			Amount:   100,
			State:    HoldStateHeld,
			Currency: "committedme:EUR",
		}
		h.CreatedAt = now
		return h
	}

	if err := valid().Validate(); err != nil {
		t.Fatalf("valid hold: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*WalletHoldDbo)
	}{
		{"empty-scope", func(h *WalletHoldDbo) { h.Scope = "" }},
		{"bad-scope-slug", func(h *WalletHoldDbo) { h.Scope = "my_app"; h.Currency = "my_app:EUR" }},
		{"empty-currency", func(h *WalletHoldDbo) { h.Currency = "" }},
		{"unscoped-currency", func(h *WalletHoldDbo) { h.Currency = "EUR" }},
		{"mismatched-product", func(h *WalletHoldDbo) { h.Scope = "committedme"; h.Currency = "my-app:EUR" }},
		{"zero-amount", func(h *WalletHoldDbo) { h.Amount = 0 }},
		{"negative-amount", func(h *WalletHoldDbo) { h.Amount = -10 }},
		{"invalid-state", func(h *WalletHoldDbo) { h.State = "invalid" }},
		{"empty-state", func(h *WalletHoldDbo) { h.State = "" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := valid()
			tc.mutate(h)
			if err := h.Validate(); err == nil {
				t.Fatalf("%s: want error", tc.name)
			}
		})
	}
}
