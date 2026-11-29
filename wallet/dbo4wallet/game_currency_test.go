package dbo4wallet

import (
	"testing"
	"time"
)

func TestIsGameCurrency(t *testing.T) {
	for _, currency := range []string{GameCoinCurrency, TestXTRCurrency} {
		if !IsGameCurrency(currency) {
			t.Errorf("IsGameCurrency(%q) = false, want true", currency)
		}
	}
	for _, c := range []string{EUR, TelegramStarsCurrency, "USD", "", "coin", "GOLD"} {
		if IsGameCurrency(c) {
			t.Errorf("IsGameCurrency(%q) = true, want false", c)
		}
	}
}

func TestWithWallet_Validate_AcceptsInternalCurrenciesAlongsideRealCurrencies(t *testing.T) {
	withCore(t, ScopeSpec{Product: "testbed", Currencies: []string{TestXTRCurrency}})
	w := WithWallet{Wallet: map[string]WalletItem{
		"games:COIN":       {Balance: 500},
		"testbed:TEST_XTR": {Balance: 20},
		"sneat:EUR":        {Balance: 100, CashIn: 100},
		"sneat:USD":        {Balance: 200, CashIn: 200},
		"sneat:XTR":        {Balance: 10},
	}}
	if err := w.Validate(); err != nil {
		t.Fatalf("WithWallet.Validate() with internal+EUR+USD+XTR: %v", err)
	}
}

func TestWithWallet_Validate_RejectsUnsupportedCurrencies(t *testing.T) {
	withCore(t)
	// A real 3-letter code that is not on the allow-list is still rejected...
	if err := (WithWallet{Wallet: map[string]WalletItem{"sneat:GBP": {Balance: 1}}}).Validate(); err == nil {
		t.Error("WithWallet.Validate() accepted unsupported currency GBP")
	}
	// ...and a 4-letter non-game code does NOT sneak in via the game path.
	if err := (WithWallet{Wallet: map[string]WalletItem{"sneat:GOLD": {Balance: 1}}}).Validate(); err == nil {
		t.Error("WithWallet.Validate() accepted 4-letter non-game code GOLD")
	}
}

func TestWalletTransactionDbo_Validate_AcceptsInternalCurrencies(t *testing.T) {
	for _, currency := range []string{GameCoinCurrency, TestXTRCurrency} {
		dbo := &WalletTransactionDbo{Type: TransactionTypeCredit, Currency: currency, Amount: 100, Balance: 100}
		dbo.CreatedAt = time.Now()
		if err := dbo.Validate(); err != nil {
			t.Fatalf("WalletTransactionDbo.Validate() for %s credit: %v", currency, err)
		}
	}
	// A 4-letter non-game currency is still rejected.
	bad := &WalletTransactionDbo{Type: TransactionTypeCredit, Currency: "GOLD", Amount: 100, Balance: 100}
	bad.CreatedAt = time.Now()
	if err := bad.Validate(); err == nil {
		t.Error("WalletTransactionDbo.Validate() accepted 4-letter non-game currency GOLD")
	}
}
