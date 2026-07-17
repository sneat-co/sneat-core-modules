package dbo4wallet

import "testing"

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
	// A WalletItem with a bad LastTransaction fails via delegation.
	if err := (&WalletItem{Balance: 1, LastTransaction: LastTransaction{MessengerChargeID: " x "}}).Validate(); err == nil {
		t.Fatal("want error from LastTransaction")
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

func TestWithWallet_GetBalanceAndValidate(t *testing.T) {
	w := WithWallet{Wallet: map[string]WalletItem{"EUR": {Balance: 42, CashIn: 42}}}
	if w.GetBalance("EUR") != 42 || w.GetBalance("XTR") != 0 {
		t.Fatalf("GetBalance wrong: %d / %d", w.GetBalance("EUR"), w.GetBalance("XTR"))
	}
	if err := w.Validate(); err != nil {
		t.Fatalf("valid wallet: %v", err)
	}
	if err := (WithWallet{Wallet: map[string]WalletItem{"eur": {}}}).Validate(); err == nil {
		t.Fatal("want error for bad currency code")
	}
	if err := (WithWallet{Wallet: map[string]WalletItem{"EUR": {Balance: -1}}}).Validate(); err == nil {
		t.Fatal("want error for bad wallet item")
	}
}

func TestValidateCurrencyCode(t *testing.T) {
	for _, ok := range []string{"EUR", "XTR"} {
		if err := validateCurrencyCode(ok); err != nil {
			t.Errorf("%s should be valid: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "EU", "EURO", "eur", "USD"} {
		if err := validateCurrencyCode(bad); err == nil {
			t.Errorf("%q should be invalid", bad)
		}
	}
}
