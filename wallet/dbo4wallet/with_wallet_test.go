package dbo4wallet

import (
	"math"
	"testing"
)

func TestWalletItem_Validate(t *testing.T) {
	if err := (&WalletItem{Balance: 10, CashIn: 5}).Validate(); err != nil {
		t.Fatalf("valid item: %v", err)
	}
	if err := (&WalletItem{Balance: -1}).Validate(); err == nil {
		t.Fatal("want error for negative balance")
	}
	if err := (&WalletItem{Balance: 10, CashIn: -1}).Validate(); err == nil {
		t.Fatal("want error for negative cashIn")
	}
	if err := (&WalletItem{Balance: 10, CashOut: -1}).Validate(); err == nil {
		t.Fatal("want error for negative cashOut")
	}
	// A WalletItem with a bad LastTransaction fails via delegation.
	if err := (&WalletItem{Balance: 1, LastTransaction: LastTransaction{MessengerChargeID: " x "}}).Validate(); err == nil {
		t.Fatal("want error from LastTransaction")
	}
}

func TestWalletItem_WithdrawableCents(t *testing.T) {
	if got := (WalletItem{CashIn: 1000, CashOut: 300}).WithdrawableCents(); got != 700 {
		t.Fatalf("withdrawable = %d, want 700", got)
	}
	// Never negative (winnings can't create withdrawable cash).
	if got := (WalletItem{CashIn: 100, CashOut: 100}).WithdrawableCents(); got != 0 {
		t.Fatalf("withdrawable = %d, want 0", got)
	}
	if got := (WalletItem{CashIn: 0, CashOut: 0}).WithdrawableCents(); got != 0 {
		t.Fatalf("withdrawable = %d, want 0", got)
	}
}

func TestLastTransaction_Validate(t *testing.T) {
	if err := (LastTransaction{MessengerChargeID: "m1", ProviderPaymentChargeID: "p1"}).Validate(); err != nil {
		t.Fatalf("valid: %v", err)
	}
	if err := (LastTransaction{MessengerChargeID: " m1"}).Validate(); err == nil {
		t.Fatal("want error for messenger id with spaces")
	}
	if err := (LastTransaction{ProviderPaymentChargeID: "p1 "}).Validate(); err == nil {
		t.Fatal("want error for provider id with spaces")
	}
}

func TestWithWallet_Validate(t *testing.T) {
	withCore(t)
	w := WithWallet{Wallet: map[string]WalletItem{"sneat:EUR": {Balance: 42, CashIn: 42}}}
	if err := w.Validate(); err != nil {
		t.Fatalf("valid wallet: %v", err)
	}
	if w.GetProductBalance(ProductSneat, "EUR") != 42 {
		t.Fatal("balance")
	}
	if err := (WithWallet{Wallet: map[string]WalletItem{"sneat:eur": {}}}).Validate(); err == nil {
		t.Fatal("want error for bad currency code")
	}
	if err := (WithWallet{Wallet: map[string]WalletItem{"sneat:EUR": {Balance: -1}}}).Validate(); err == nil {
		t.Fatal("want error for bad wallet item")
	}
	if err := (WithWallet{Wallet: map[string]WalletItem{"EUR": {Balance: 1}}}).Validate(); err == nil {
		t.Fatal("a plain key must be refused")
	}
}

func TestValidateCurrencyCode(t *testing.T) {
	for _, ok := range []string{"EUR", "USD", "XTR"} {
		if err := validateCurrencyCode(ok); err != nil {
			t.Errorf("%s should be valid: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "EU", "EURO", "eur", "GBP"} {
		if err := validateCurrencyCode(bad); err == nil {
			t.Errorf("%q should be invalid", bad)
		}
	}
}

func TestTopupCeilingAfterServiceRefund(t *testing.T) {
	for _, tc := range []struct {
		wallet WalletItem
		want   int
	}{
		{WalletItem{CashIn: 1000, CashOut: 1800, ServiceNetOutMinor: 1800}, 1000},
		{WalletItem{CashIn: math.MaxInt, CashOut: math.MaxInt, ServiceNetOutMinor: 1800}, 1800},
		{WalletItem{CashIn: 1000, CashOut: 20}, 980},
		{WalletItem{CashIn: 1000, ServiceNetOutMinor: 1}, 0},
	} {
		if got := tc.wallet.WithdrawableCents(); got != tc.want {
			t.Fatalf("%+v: %d", tc.wallet, got)
		}
	}
	malformed := WalletItem{ServiceNetOutMinor: -1}
	if malformed.Validate() == nil {
		t.Fatal("negative service counter")
	}
}

// The combined ceiling (owner, 2026-11-27): top-ups plus released earnings,
// less top-up outflows, i.e. CashIn + EarnedIn − (CashOut − ServiceNetOutMinor).
func TestWithdrawableCombinesEarningsAndServiceRefunds(t *testing.T) {
	for _, tc := range []struct {
		name   string
		wallet WalletItem
		want   int
	}{
		{"earnings add headroom", WalletItem{CashIn: 1000, EarnedIn: 500, CashOut: 300}, 1200},
		{"service refunds do not consume headroom", WalletItem{CashIn: 1000, EarnedIn: 500, CashOut: 1800, ServiceNetOutMinor: 1800}, 1500},
		{"mixed outflows", WalletItem{CashIn: 1000, EarnedIn: 500, CashOut: 1900, ServiceNetOutMinor: 1000}, 600},
		{"earnings only", WalletItem{EarnedIn: 700}, 700},
		{"held money is not headroom", WalletItem{CashIn: 100, Held: 900}, 100},
		{"negative earned fails closed", WalletItem{CashIn: 1000, EarnedIn: -1}, 0},
		{"overflowing ceiling fails closed", WalletItem{CashIn: math.MaxInt, EarnedIn: 1}, 0},
		{"floored at zero", WalletItem{CashIn: 100, EarnedIn: 100, CashOut: 300}, 0},
	} {
		if got := tc.wallet.WithdrawableCents(); got != tc.want {
			t.Errorf("%s: %+v: got %d want %d", tc.name, tc.wallet, got, tc.want)
		}
	}
}
