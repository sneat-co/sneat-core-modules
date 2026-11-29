package dbo4wallet

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func withRegistry(t *testing.T, specs ...ScopeSpec) {
	t.Helper()
	ResetScopeRegistry()
	t.Cleanup(ResetScopeRegistry)
	for _, s := range specs {
		require.NoError(t, RegisterScope(s))
	}
}

func TestScopedCurrencySyntax(t *testing.T) {
	for _, k := range []string{"committedme:EUR", "my-app:USD", "a1:XTR"} {
		require.True(t, IsScopedCurrency(k), k)
	}
	for _, k := range []string{"EUR", "", ":EUR", "App:EUR", "app:eur", "app:EURO", "1app:EUR", "app:EUR:EUR", "app :EUR"} {
		require.False(t, IsScopedCurrency(k), k)
	}
	p, c, ok := ParseScopedCurrency("committedme:EUR")
	require.True(t, ok)
	require.Equal(t, "committedme", p)
	require.Equal(t, "EUR", c)
	_, _, ok = ParseScopedCurrency("EUR")
	require.False(t, ok)
	require.NoError(t, ValidateProductSlug("ask-stage2"))
	require.Error(t, ValidateProductSlug("Ask"))
	require.Error(t, ValidateProductSlug(""))
}

func TestRegisterScope(t *testing.T) {
	withRegistry(t)
	require.Error(t, RegisterScope(ScopeSpec{Product: "Bad", Currencies: []string{"EUR"}}))
	require.Error(t, RegisterScope(ScopeSpec{Product: "ok"}))
	require.Error(t, RegisterScope(ScopeSpec{Product: "ok", Currencies: []string{"eur"}}))
	require.Error(t, RegisterScope(ScopeSpec{Product: "ok", Currencies: []string{"EURO"}}))
	err := RegisterScope(ScopeSpec{Product: "ok", Currencies: []string{GameCoinCurrency}})
	require.True(t, errors.Is(err, ErrGameCurrencyNotAllowed))

	cur := []string{"EUR"}
	require.NoError(t, RegisterScope(ScopeSpec{Product: "ok", Currencies: cur, TopUpAllowed: true}))
	cur[0] = "USD" // the registry keeps its own copy
	spec, found := GetScopeSpec("ok")
	require.True(t, found)
	require.Equal(t, []string{"EUR"}, spec.Currencies)
	spec.Currencies[0] = "USD"
	again, _ := GetScopeSpec("ok")
	require.Equal(t, []string{"EUR"}, again.Currencies)
	_, found = GetScopeSpec("missing")
	require.False(t, found)
}

func TestWalletKey(t *testing.T) {
	withRegistry(t,
		ScopeSpec{Product: "committedme", Currencies: []string{"EUR"}, TopUpAllowed: true},
		ScopeSpec{Product: "askstage", Currencies: []string{"EUR", "XTR"}},
	)
	key, err := WalletKey("", "EUR")
	require.NoError(t, err)
	require.Equal(t, "EUR", key)
	key, err = WalletKey("", GameCoinCurrency)
	require.NoError(t, err)
	require.Equal(t, "COIN", key)
	key, err = WalletKey("committedme", "EUR")
	require.NoError(t, err)
	require.Equal(t, "committedme:EUR", key)

	_, err = WalletKey("committedme", GameCoinCurrency)
	require.True(t, errors.Is(err, ErrGameCurrencyNotAllowed))
	_, err = WalletKey("Bad Slug", "EUR")
	require.Error(t, err)
	_, err = WalletKey("nobody", "EUR")
	require.True(t, errors.Is(err, ErrScopedCurrencyNotAllowed))
	_, err = WalletKey("committedme", "USD")
	require.True(t, errors.Is(err, ErrScopedCurrencyNotAllowed))

	key, err = TopUpWalletKey("", "EUR")
	require.NoError(t, err)
	require.Equal(t, "EUR", key)
	key, err = TopUpWalletKey("committedme", "EUR")
	require.NoError(t, err)
	require.Equal(t, "committedme:EUR", key)
	_, err = TopUpWalletKey("askstage", "EUR")
	require.True(t, errors.Is(err, ErrScopedCurrencyNotAllowed))
	_, err = TopUpWalletKey("nobody", "EUR")
	require.True(t, errors.Is(err, ErrScopedCurrencyNotAllowed))
}

func TestWithWallet_ProductAccessors(t *testing.T) {
	withRegistry(t, ScopeSpec{Product: "committedme", Currencies: []string{"EUR"}})
	w := WithWallet{Wallet: map[string]WalletItem{"EUR": {Balance: 1}, "committedme:EUR": {Balance: 2}}}
	item, err := w.WalletItemOf("committedme", "EUR")
	require.NoError(t, err)
	require.Equal(t, 2, item.Balance)
	item, err = w.WalletItemOf("", "EUR")
	require.NoError(t, err)
	require.Equal(t, 1, item.Balance)
	_, err = w.WalletItemOf("nobody", "EUR")
	require.Error(t, err)
	require.Equal(t, 2, w.GetProductBalance("committedme", "EUR"))
	require.Zero(t, w.GetProductBalance("nobody", "EUR"))
	require.Zero(t, w.GetProductBalance("committedme", "USD"))
}

func TestWithWallet_ValidateProductKeys(t *testing.T) {
	withRegistry(t, ScopeSpec{Product: "committedme", Currencies: []string{"EUR"}})
	promo := func(cur string) []PromoCredit {
		return []PromoCredit{{ID: "p", Amount: 5, Remaining: 5, Currency: cur, Source: PromoSource{Kind: PromoSourceInvite, ID: "p"}, GrantedAt: time.Unix(1, 0).UTC()}}
	}
	ok := WithWallet{Wallet: map[string]WalletItem{
		"EUR":             {Balance: 1},
		"committedme:EUR": {Balance: 2, PromoAmount: 5, Promos: promo("EUR")},
	}}
	require.NoError(t, ok.Validate())

	for name, w := range map[string]map[string]WalletItem{
		"unregistered product":        {"nobody:EUR": {Balance: 1}},
		"unregistered currency":       {"committedme:USD": {Balance: 1}},
		"malformed key":               {"committedme:eur": {Balance: 1}},
		"two colons":                  {"a:b:EUR": {Balance: 1}},
		"unsupported currency":        {"EUR2": {Balance: 1}},
		"negative balance":            {"committedme:EUR": {Balance: -1}},
		"promo of the wrong currency": {"committedme:EUR": {Balance: 1, PromoAmount: 5, Promos: promo("USD")}},
	} {
		require.Error(t, WithWallet{Wallet: w}.Validate(), name)
	}
	// An unsupported ISO code is refused even when registered.
	ResetScopeRegistry()
	t.Cleanup(ResetScopeRegistry)
	require.Error(t, RegisterScope(ScopeSpec{Product: "committedme", Currencies: []string{"ABC"}}))
	require.Error(t, WithWallet{Wallet: map[string]WalletItem{"committedme:ABC": {Balance: 1}}}.Validate())
}

func TestValidateOptionalProduct(t *testing.T) {
	require.NoError(t, validateOptionalProduct(""))
	require.NoError(t, validateOptionalProduct("ask-stage"))
	require.Error(t, validateOptionalProduct("Ask"))

	txn := &WalletTransactionDbo{Type: TransactionTypeCredit, Currency: "EUR", Product: "committedme", Amount: 1}
	txn.CreatedAt = time.Now()
	require.NoError(t, txn.Validate())
	txn.Product = "Bad"
	require.Error(t, txn.Validate())

	purchase := WalletPurchaseDbo{CreatedAt: time.Unix(5, 0), Kind: WalletPurchaseKind, Currency: EUR, Product: "committedme", Amount: 10, PaidAmount: 10, TransactionID: "t"}
	require.NoError(t, purchase.Validate())
	purchase.Product = "Bad"
	require.Error(t, purchase.Validate())
}

func TestRegisterScope_ReRegistration(t *testing.T) {
	ResetScopeRegistry()
	t.Cleanup(ResetScopeRegistry)
	spec := ScopeSpec{Product: "committedme", Currencies: []string{"EUR", "USD"}, TopUpAllowed: true}
	require.NoError(t, RegisterScope(spec))
	// The same spec (any currency order) is a no-op.
	require.NoError(t, RegisterScope(ScopeSpec{Product: "committedme", Currencies: []string{"USD", "EUR"}, TopUpAllowed: true}))
	// A different spec is an error and leaves the original in place.
	require.Error(t, RegisterScope(ScopeSpec{Product: "committedme", Currencies: []string{"EUR", "USD"}}))
	require.Error(t, RegisterScope(ScopeSpec{Product: "committedme", Currencies: []string{"EUR"}, TopUpAllowed: true}))
	got, ok := GetScopeSpec("committedme")
	require.True(t, ok)
	require.Equal(t, spec, got)
}

func TestWalletKey_PlainRefusesPrecomposedKey(t *testing.T) {
	_, err := WalletKey("", "askstage:EUR")
	require.ErrorIs(t, err, ErrScopedCurrencyNotAllowed)
	_, err = TopUpWalletKey("", "askstage:EUR")
	require.ErrorIs(t, err, ErrScopedCurrencyNotAllowed)
	_, err = (WithWallet{}).WalletItemOf("", "askstage:EUR")
	require.Error(t, err)
	for _, c := range []string{"EUR", "COIN", "TEST_XTR"} {
		k, err := WalletKey("", c)
		require.NoError(t, err)
		require.Equal(t, c, k)
	}
}
