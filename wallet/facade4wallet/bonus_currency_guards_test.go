package facade4wallet

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

// BONUS (a product's non-cash bonus credit, founder 2026-12-04) must be refused
// by every real-money seam, exactly as COIN and TEST_XTR are, and still move
// through internal credits and spends.

const bonusProduct = "onedollarspot"

func registerBonusProduct(t *testing.T) {
	t.Helper()
	require.NoError(t, dbo4wallet.RegisterScope(dbo4wallet.ScopeSpec{Product: bonusProduct, Currencies: []string{dbo4wallet.USD, dbo4wallet.BonusCurrency}}))
}

func TestBonus_TopupRefused(t *testing.T) {
	registerBonusProduct(t)
	req := TopupUserWalletRequest{Product: bonusProduct, Currency: dbo4wallet.BonusCurrency, Amount: 100, PaymentProviderChargeID: "ch_1"}
	err := req.Validate()
	require.Error(t, err)
	require.ErrorContains(t, err, dbo4wallet.ErrGameCurrencyNotAllowed.Error())
}

func TestBonus_DirectPaymentRefused(t *testing.T) {
	req := DirectPaymentRequest{Operation: "donation", Currency: dbo4wallet.BonusCurrency, Amount: 100, AppPlatform: "telegram", AppID: "SneatBot"}
	err := req.Validate()
	require.Error(t, err)
	require.ErrorContains(t, err, dbo4wallet.ErrGameCurrencyNotAllowed.Error())
}

func TestBonus_WithdrawRefused(t *testing.T) {
	registerBonusProduct(t)
	_, err := WithdrawFromUserWallet(nil, WalletMoveRequest{Product: bonusProduct, Currency: dbo4wallet.BonusCurrency, Amount: 1, IdempotencyKey: "k"})
	require.True(t, errors.Is(err, dbo4wallet.ErrGameCurrencyNotAllowed), "err = %v", err)
}

func TestBonus_PromoGrantRefused(t *testing.T) {
	registerBonusProduct(t)
	w := newPromoWorld(t, 0)
	_, err := GrantPromoCredit(w.ctx, GrantPromoCreditRequest{Product: bonusProduct, Currency: dbo4wallet.BonusCurrency, Amount: 100, IdempotencyKey: "g-bonus",
		Source: dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op"}})
	require.ErrorContains(t, err, dbo4wallet.ErrGameCurrencyNotAllowed.Error())
}

func TestBonus_ServiceWithdrawalAndCombinedReturnRefused(t *testing.T) {
	registerBonusProduct(t)
	ctx := facade.NewContextWithUserID(context.Background(), "u-bonus")
	opID := "wd_" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	err := ApplyProductServiceWithdrawalTx(ctx, &faultyTx{}, bonusProduct, opID, dbo4wallet.BonusCurrency, 100, ReserveServiceWithdrawal)
	require.ErrorContains(t, err, "invalid service withdrawal identity, currency or amount")
	credit := WalletMoveRequest{Product: bonusProduct, Currency: dbo4wallet.BonusCurrency, Amount: 100, IdempotencyKey: "ret-bonus", Operation: "purchase-return"}
	err = CreditAndReserveServiceWithdrawalTx(ctx, &faultyTx{}, credit, opID)
	require.ErrorContains(t, err, "invalid combined purchase return or withdrawal identity")
}

func TestBonus_BotInvoiceBindingRefused(t *testing.T) {
	b := invoiceBinding()
	b.Currency = dbo4wallet.BonusCurrency
	require.False(t, b.valid(b.AppUserID))
}

// BONUS still moves through internal credits and spends.
func TestBonus_InternalCreditAndSpendWork(t *testing.T) {
	registerBonusProduct(t)
	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u-bonus-move")
	ctx := invoiceContext(db, "u-bonus-move")
	bal, err := CreditUserWallet(ctx, WalletMoveRequest{Product: bonusProduct, Currency: dbo4wallet.BonusCurrency, Amount: 30, IdempotencyKey: "bonus-grant", Operation: "bonus"})
	require.NoError(t, err)
	require.Equal(t, 30, bal)
	bal, err = SpendFromUserWallet(ctx, WalletMoveRequest{Product: bonusProduct, Currency: dbo4wallet.BonusCurrency, Amount: 10, IdempotencyKey: "bonus-spend", Operation: "placement"})
	require.NoError(t, err)
	require.Equal(t, 20, bal)
	w := ppWallet(t, db, "u-bonus-move")
	require.Equal(t, dbo4wallet.WalletItem{Balance: 20}, w["onedollarspot:BONUS"])
}

// The Paymentus batch reserve and provider outflow are cash-out seams too.
func TestBonus_BatchReserveAndProviderOutflowRefused(t *testing.T) {
	registerBonusProduct(t)
	ctx := facade.NewContextWithUserID(context.Background(), "u-bonus")
	parts := []ServiceWithdrawalPart{{OperationID: "wd_" + strings.Repeat("c", 64), AmountMinor: 100}}
	_, err := ApplyProductServiceWithdrawalsTx(ctx, &faultyTx{}, bonusProduct, dbo4wallet.BonusCurrency, parts, ReserveServiceWithdrawal)
	require.ErrorContains(t, err, "invalid service withdrawal identity, currency or amount")
	for _, m := range []ProviderOutflowMovement{ProviderOutflowOut, ProviderOutflowBack} {
		o := ProviderOutflow{Handle: "refund-provider:x", Operation: "refund", Currency: dbo4wallet.BonusCurrency, AmountMinor: 100}
		if m == ProviderOutflowBack {
			o.Handle, o.OutHandle = "refund-reversed:x", "refund-provider:x"
		}
		_, err = ApplyProductProviderOutflowTx(ctx, &faultyTx{}, bonusProduct, m, o)
		require.ErrorContains(t, err, "currency", string(m))
	}
}
