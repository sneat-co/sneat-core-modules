package dbo4wallet

import (
	"testing"
	"time"
)

func TestWalletTransactionDbo_Validate(t *testing.T) {
	valid := func() *WalletTransactionDbo {
		dbo := &WalletTransactionDbo{Type: TransactionTypeCredit, Currency: "EUR", Amount: 10, Balance: 10}
		dbo.CreatedAt = time.Now()
		return dbo
	}
	if err := valid().Validate(); err != nil {
		t.Fatalf("valid credit: %v", err)
	}
	debit := valid()
	debit.Type = TransactionTypeDebit
	debit.Amount = -10
	if err := debit.Validate(); err != nil {
		t.Fatalf("valid debit: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*WalletTransactionDbo)
	}{
		{"zero-amount", func(d *WalletTransactionDbo) { d.Amount = 0 }},
		{"credit-negative", func(d *WalletTransactionDbo) { d.Type = TransactionTypeCredit; d.Amount = -1 }},
		{"debit-positive", func(d *WalletTransactionDbo) { d.Type = TransactionTypeDebit; d.Amount = 1 }},
		{"empty-type", func(d *WalletTransactionDbo) { d.Type = "" }},
		{"empty-currency", func(d *WalletTransactionDbo) { d.Currency = "" }},
		{"bad-currency-len", func(d *WalletTransactionDbo) { d.Currency = "EU" }},
		{"unsupported-currency", func(d *WalletTransactionDbo) { d.Currency = "USD" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dbo := valid()
			tc.mutate(dbo)
			if err := dbo.Validate(); err == nil {
				t.Fatalf("%s: want error", tc.name)
			}
		})
	}
}
