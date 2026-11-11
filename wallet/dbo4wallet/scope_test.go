package dbo4wallet

import (
	"testing"
)

func TestIsScopedCurrency(t *testing.T) {
	cases := []struct {
		key   string
		valid bool
	}{
		{"committedme:EUR", true},
		{"my-app:USD", true},
		{"app2:EUR", true},
		{"a:XTR", true},
		{"my_app:EUR", false},       // underscore not allowed in slug
		{"MyApp:EUR", false},        // uppercase not allowed in slug
		{"2app:EUR", false},         // slug must start with letter
		{"committedme:eur", false},  // currency must be uppercase
		{"committedme:EURO", false}, // currency must be 3 letters
		{"committedme", false},      // missing currency
		{"EUR", false},              // unscoped
		{"COIN", false},             // game currency
		{"TEST_XTR", false},         // game currency
		{"", false},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			if got := IsScopedCurrency(tc.key); got != tc.valid {
				t.Fatalf("IsScopedCurrency(%q) = %v, want %v", tc.key, got, tc.valid)
			}
		})
	}
}

func TestValidateProductSlug(t *testing.T) {
	for _, ok := range []string{"committedme", "my-app", "app2", "a"} {
		if err := ValidateProductSlug(ok); err != nil {
			t.Errorf("ValidateProductSlug(%q) unexpected err: %v", ok, err)
		}
	}
	for _, bad := range []string{"my_app", "MyApp", "2app", "", "-app"} {
		if err := ValidateProductSlug(bad); err == nil {
			t.Errorf("ValidateProductSlug(%q) should fail", bad)
		}
	}
}

func TestScopeRegistry_Lifecycle(t *testing.T) {
	ResetScopeRegistry()
	defer ResetScopeRegistry()

	// Before registration: unregistered move fails closed
	if _, err := ValidateScopeMove("committedme:EUR", OpCmHold); err != ErrScopedCurrencyNotAllowed {
		t.Fatalf("unregistered move: want ErrScopedCurrencyNotAllowed, got %v", err)
	}

	// Bad slug fails registration
	badSpec := ScopeSpec{
		Product:    "my_app",
		Currencies: []string{"EUR"},
	}
	if err := RegisterScope(badSpec); err == nil {
		t.Fatal("RegisterScope: want err on bad slug")
	}

	// Register committedme
	spec := ScopeSpec{
		Product:                    "committedme",
		Currencies:                 []string{"EUR"},
		TopUpAllowed:               true,
		RefundableToOriginalMethod: true,
		MaxOverdraft:               1000,
		Operations: []string{
			OpCmHold,
			OpCmHoldRelease,
			OpCmCharge,
			OpCmCredit,
			OpCmReversal,
			"topup",
		},
	}
	if err := RegisterScope(spec); err != nil {
		t.Fatalf("RegisterScope: %v", err)
	}

	// Fetch registered spec
	gotSpec, ok := GetScopeSpec("committedme")
	if !ok || gotSpec.MaxOverdraft != 1000 {
		t.Fatalf("GetScopeSpec: ok=%v, spec=%+v", ok, gotSpec)
	}

	// Valid move succeeds
	if s, err := ValidateScopeMove("committedme:EUR", OpCmCharge); err != nil || s.MaxOverdraft != 1000 {
		t.Fatalf("ValidateScopeMove valid: %v", err)
	}

	// Unregistered currency in registered product fails
	if _, err := ValidateScopeMove("committedme:USD", OpCmCharge); err != ErrScopedCurrencyNotAllowed {
		t.Fatalf("unregistered currency: want ErrScopedCurrencyNotAllowed, got %v", err)
	}

	// Empty operation fails (M1)
	if _, err := ValidateScopeMove("committedme:EUR", ""); err != ErrScopedCurrencyNotAllowed {
		t.Fatalf("empty operation: want ErrScopedCurrencyNotAllowed, got %v", err)
	}

	// Unregistered operation fails
	if _, err := ValidateScopeMove("committedme:EUR", "unregistered-op"); err != ErrScopedCurrencyNotAllowed {
		t.Fatalf("unregistered operation: want ErrScopedCurrencyNotAllowed, got %v", err)
	}

	// Non-scoped key fails
	if _, err := ValidateScopeMove("EUR", "topup"); err != ErrScopedCurrencyNotAllowed {
		t.Fatalf("non-scoped: want ErrScopedCurrencyNotAllowed, got %v", err)
	}
}

func TestScopeRegistry_SliceImmutabilityAndConcurrency(t *testing.T) {
	ResetScopeRegistry()
	defer ResetScopeRegistry()

	currencies := []string{"EUR"}
	operations := []string{OpCmCharge}
	spec := ScopeSpec{
		Product:      "committedme",
		Currencies:   currencies,
		Operations:   operations,
		MaxOverdraft: 1000,
	}
	if err := RegisterScope(spec); err != nil {
		t.Fatalf("register: %v", err)
	}

	// Mutate original slice after registration: registry must NOT be affected
	currencies[0] = "USD"
	operations[0] = "malicious_op"

	if _, err := ValidateScopeMove("committedme:USD", "malicious_op"); err != ErrScopedCurrencyNotAllowed {
		t.Fatal("registry was mutated by external slice mutation")
	}
	if _, err := ValidateScopeMove("committedme:EUR", OpCmCharge); err != nil {
		t.Fatalf("valid move must still pass: %v", err)
	}

	// Mutate slice returned by GetScopeSpec: registry must NOT be affected
	got, ok := GetScopeSpec("committedme")
	if !ok {
		t.Fatal("expected registered spec")
	}
	got.Currencies[0] = "GBP"
	got.Operations[0] = "evil_op"

	if _, err := ValidateScopeMove("committedme:GBP", "evil_op"); err != ErrScopedCurrencyNotAllowed {
		t.Fatal("registry was mutated by GetScopeSpec return value mutation")
	}
	if _, err := ValidateScopeMove("committedme:EUR", OpCmCharge); err != nil {
		t.Fatalf("valid move must still pass after return value mutation: %v", err)
	}

	// Mutate slice returned by ValidateScopeMove: registry must NOT be affected
	valSpec, err := ValidateScopeMove("committedme:EUR", OpCmCharge)
	if err != nil {
		t.Fatal(err)
	}
	valSpec.Currencies[0] = "JPY"
	if _, err := ValidateScopeMove("committedme:JPY", OpCmCharge); err != ErrScopedCurrencyNotAllowed {
		t.Fatal("registry was mutated by ValidateScopeMove return value mutation")
	}

	// Concurrent reads do not race
	done := make(chan struct{})
	for i := 0; i < 8; i++ {
		go func() {
			for {
				select {
				case <-done:
					return
				default:
					_, _ = GetScopeSpec("committedme")
					_, _ = ValidateScopeMove("committedme:EUR", OpCmCharge)
				}
			}
		}()
	}
	close(done)
}

func TestScopeRegistry_ValidationErrors(t *testing.T) {
	ResetScopeRegistry()
	defer ResetScopeRegistry()

	// Empty currencies
	if err := RegisterScope(ScopeSpec{Product: "test-prod", Currencies: nil}); err == nil {
		t.Fatal("expected error on empty currencies")
	}

	// Invalid currency length != 3
	if err := RegisterScope(ScopeSpec{Product: "test-prod", Currencies: []string{"US"}}); err == nil {
		t.Fatal("expected error on currency len != 3")
	}

	// Invalid currency not uppercase
	if err := RegisterScope(ScopeSpec{Product: "test-prod", Currencies: []string{"eur"}}); err == nil {
		t.Fatal("expected error on lowercase currency")
	}

	// Negative max overdraft
	if err := RegisterScope(ScopeSpec{Product: "test-prod", Currencies: []string{"EUR"}, MaxOverdraft: -1}); err == nil {
		t.Fatal("expected error on negative max overdraft")
	}

	// Get non-existent spec
	if _, ok := GetScopeSpec("nonexistent"); ok {
		t.Fatal("expected false for nonexistent product spec")
	}
}
