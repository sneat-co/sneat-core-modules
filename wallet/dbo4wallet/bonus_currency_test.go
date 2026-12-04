package dbo4wallet

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// BONUS is a product's non-cash bonus currency (founder, 2026-12-04:
// onedollarspot:USD for paid credits, onedollarspot:BONUS for bonus credits).
// It is guarded exactly as COIN and TEST_XTR: internal credits and spends only.

func TestBonusCurrency_IsNonCash(t *testing.T) {
	require.Equal(t, "BONUS", BonusCurrency)
	require.True(t, IsGameCurrency(BonusCurrency), "BONUS must be in the non-cash set")
}

func TestBonusCurrency_AnyProductMayRegisterIt(t *testing.T) {
	withCore(t)
	require.NoError(t, RegisterScope(ScopeSpec{Product: "onedollarspot", Currencies: []string{USD, BonusCurrency}}))
	key, err := WalletKey("onedollarspot", BonusCurrency)
	require.NoError(t, err)
	require.Equal(t, "onedollarspot:BONUS", key)
	require.True(t, IsScopedCurrency(key))
	// A product listing BONUS can never be top-up-able, as for TEST_XTR.
	err = RegisterScope(ScopeSpec{Product: "bonus-topup", Currencies: []string{USD, BonusCurrency}, TopUpAllowed: true})
	require.ErrorIs(t, err, ErrGameCurrencyNotAllowed)
	// COIN stays reserved for the games product.
	err = RegisterScope(ScopeSpec{Product: "coin-bonus", Currencies: []string{BonusCurrency, GameCoinCurrency}})
	require.ErrorIs(t, err, ErrGameCurrencyNotAllowed)
}

func TestBonusCurrency_WalletAndJournalAcceptIt(t *testing.T) {
	withCore(t, ScopeSpec{Product: "onedollarspot", Currencies: []string{USD, BonusCurrency}})
	w := WithWallet{Wallet: map[string]WalletItem{
		"onedollarspot:USD":   {Balance: 300, CashIn: 300},
		"onedollarspot:BONUS": {Balance: 50},
	}}
	require.NoError(t, w.Validate())

	dbo := &WalletTransactionDbo{Type: TransactionTypeCredit, Currency: BonusCurrency, Product: "onedollarspot", Amount: 50, Balance: 50}
	dbo.CreatedAt = time.Now()
	require.NoError(t, dbo.Validate())
}

func TestBonusCurrency_RefusedAsEarning(t *testing.T) {
	v := validServiceEarning()
	v.Currency = BonusCurrency
	err := v.Validate()
	require.Error(t, err)
	require.True(t, strings.Contains(err.Error(), ErrGameCurrencyNotAllowed.Error()), "earning err = %v", err)
}

func TestBonusCurrency_RefusedAsPromoCredit(t *testing.T) {
	err := validatePromoCurrency(BonusCurrency)
	require.True(t, errors.Is(err, ErrGameCurrencyNotAllowed), "promo err = %v", err)
}
