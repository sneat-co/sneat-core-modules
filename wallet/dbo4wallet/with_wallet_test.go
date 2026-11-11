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
	if err := (&WalletItem{Balance: 10, CashOut: -1}).Validate(); err == nil {
		t.Fatal("want error for negative cashOut")
	}
	if err := (&WalletItem{Balance: 10, Held: -1}).Validate(); err == nil {
		t.Fatal("want error for negative held")
	}
	if err := (&WalletItem{Balance: 10, OverdraftLimit: -1}).Validate(); err == nil {
		t.Fatal("want error for negative overdraftLimit")
	}
	if err := (&WalletItem{Balance: 10, Seq: -1}).Validate(); err == nil {
		t.Fatal("want error for negative seq")
	}
	// -1000 (-€10.00) against OverdraftLimit 1000 passes
	if err := (&WalletItem{Balance: -1000, OverdraftLimit: 1000}).Validate(); err != nil {
		t.Fatalf("Balance -1000 against OverdraftLimit 1000 should pass: %v", err)
	}
	// -1001 (-€10.01) against OverdraftLimit 1000 fails
	if err := (&WalletItem{Balance: -1001, OverdraftLimit: 1000}).Validate(); err == nil {
		t.Fatal("Balance -1001 against OverdraftLimit 1000 must fail Validate")
	}
	// A WalletItem with a bad LastTransaction fails via delegation.
	if err := (&WalletItem{Balance: 1, LastTransaction: LastTransaction{MessengerChargeID: " x "}}).Validate(); err == nil {
		t.Fatal("want error from LastTransaction")
	}
}

func TestWalletItem_Available(t *testing.T) {
	item := WalletItem{Balance: 1000, Held: 300}
	if got := item.Available(); got != 700 {
		t.Fatalf("Available = %d, want 700", got)
	}
	// Negative balance Available
	itemNeg := WalletItem{Balance: -400, Held: 200}
	if got := itemNeg.Available(); got != -600 {
		t.Fatalf("Available = %d, want -600", got)
	}

	// Held <= 0 returns Balance directly
	if got := (WalletItem{Balance: 50, Held: 0}).Available(); got != 50 {
		t.Fatalf("Available with Held=0: got %d, want 50", got)
	}
	if got := (WalletItem{Balance: 50, Held: -10}).Available(); got != 50 {
		t.Fatalf("Available with Held=-10: got %d, want 50", got)
	}

	// Underflow protection returns minInt
	const minInt = -1 << 63
	if got := (WalletItem{Balance: minInt, Held: 10}).Available(); got != minInt {
		t.Fatalf("Available underflow: got %d, want %d", got, minInt)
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
	for _, ok := range []string{"EUR", "USD", "XTR", "committedme:EUR", "my-app:USD", "app2:EUR"} {
		if err := validateCurrencyCode(ok); err != nil {
			t.Errorf("%s should be valid: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "EU", "EURO", "eur", "GBP", "my_app:EUR", "MyApp:EUR", "2app:EUR", "committedme:eur", "committedme:EURO", "committedme"} {
		if err := validateCurrencyCode(bad); err == nil {
			t.Errorf("%q should be invalid", bad)
		}
	}
}

func TestWithWallet_UnregisteredScopedBalanceSavesSuccessfully(t *testing.T) {
	// A process that registered NO scope reads a user whose Wallet holds
	// committedme:EUR with Balance −€4.00 (-400 cents) and OverdraftLimit 1000,
	// changes an unrelated field and saves it: Validate() must pass with no registry.
	ResetScopeRegistry()
	w := WithWallet{
		Wallet: map[string]WalletItem{
			"committedme:EUR": {
				Balance:        -400,
				OverdraftLimit: 1000,
				Held:           100,
				Seq:            5,
			},
		},
	}
	if err := w.Validate(); err != nil {
		t.Fatalf("Unregistered scoped balance validation must pass: %v", err)
	}
}

func TestWithWallet_GameCurrencyGuards(t *testing.T) {
	// Game currency balances must remain non-negative
	wNeg := WithWallet{
		Wallet: map[string]WalletItem{
			GameCoinCurrency: {Balance: -1},
		},
	}
	if err := wNeg.Validate(); err == nil {
		t.Fatal("game currency negative balance must fail WithWallet.Validate")
	}

	// Game currency must not have overdraft limit
	wOD := WithWallet{
		Wallet: map[string]WalletItem{
			GameCoinCurrency: {Balance: 10, OverdraftLimit: 100},
		},
	}
	if err := wOD.Validate(); err == nil {
		t.Fatal("game currency with overdraft limit must fail WithWallet.Validate")
	}

	// Game currency must not have held
	wHeld := WithWallet{
		Wallet: map[string]WalletItem{
			GameCoinCurrency: {Balance: 10, Held: 5},
		},
	}
	if err := wHeld.Validate(); err == nil {
		t.Fatal("game currency with held must fail WithWallet.Validate")
	}
}
