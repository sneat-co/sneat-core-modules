package facade4wallet_test

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/facade4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
)

// Codex review 1 of 5179545 (2026-12-04): four blockers and a bounds check.

func forfeitLeg(key string) facade4wallet.UserWalletLeg {
	return facade4wallet.UserWalletLeg{Kind: facade4wallet.WalletMoveForfeit, WalletMoveRequest: facade4wallet.WalletMoveRequest{
		Product: odsProduct, Currency: dbo4wallet.BonusCurrency, IdempotencyKey: key, Operation: "withdrawal-bonus-forfeit",
	}}
}

// Blocker 1: a withdrawal that found no BONUS still records its forfeit, so
// a retry after a later grant cannot spend that grant.
func TestReview1_ForfeitOfZeroIsDurable(t *testing.T) {
	db := seedPlacement(t)
	_, err := runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{
		odsLeg(facade4wallet.WalletMoveSpend, dbo4wallet.BonusCurrency, 30, "spent-bonus", "placement"),
	}}})
	require.NoError(t, err)
	withdrawal := []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{
		odsLeg(facade4wallet.WalletMoveSpend, dbo4wallet.USD, 100, "wd-1-usd", "withdrawal"),
		forfeitLeg("wd-1-bonus"),
	}}}
	writes, err := runMoves(t, db, withdrawal)
	require.NoError(t, err)
	require.Equal(t, 2+1+1, writes, "USD journal row and receipt, the forfeit receipt alone, the user document")
	require.True(t, applied(t, db, "u-buyer", "wd-1-bonus"), "nothing to forfeit is still recorded")

	_, err = runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{
		odsLeg(facade4wallet.WalletMoveCredit, dbo4wallet.BonusCurrency, 5, "later-grant", "bonus"),
	}}})
	require.NoError(t, err)
	writes, err = runMoves(t, db, withdrawal) // the retry
	require.NoError(t, err)
	require.Zero(t, writes)
	require.Equal(t, 5, odsWallet(t, db, "u-buyer")["onedollarspot:BONUS"].Balance, "the later grant survives the retry")
	require.Equal(t, 400, odsWallet(t, db, "u-buyer")["onedollarspot:USD"].Balance)
}

func TestReview1_ForfeitTakesTheWholeBalanceOnce(t *testing.T) {
	db := seedPlacement(t) // BONUS 30
	legs := []facade4wallet.UserWalletLeg{
		odsLeg(facade4wallet.WalletMoveCredit, dbo4wallet.BonusCurrency, 5, "same-call-grant", "bonus"),
		forfeitLeg("wd-2-bonus"), // sees 35: legs apply in order
	}
	writes, err := runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: legs}})
	require.NoError(t, err)
	require.Equal(t, 2*2+1, writes)
	require.Zero(t, odsWallet(t, db, "u-buyer")["onedollarspot:BONUS"].Balance)
	ops, amounts := journalOps(t, db, "u-buyer")
	require.Contains(t, ops, "withdrawal-bonus-forfeit")
	require.Contains(t, amounts, -35)

	_, err = runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{
		odsLeg(facade4wallet.WalletMoveCredit, dbo4wallet.BonusCurrency, 7, "grant-after", "bonus"),
	}}})
	require.NoError(t, err)
	writes, err = runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{forfeitLeg("wd-2-bonus")}}})
	require.NoError(t, err)
	require.Zero(t, writes)
	require.Equal(t, 7, odsWallet(t, db, "u-buyer")["onedollarspot:BONUS"].Balance)

	// A forfeit names no amount, and its key cannot be reused by another kind of leg.
	withAmount := forfeitLeg("wd-3-bonus")
	withAmount.Amount = 7
	_, err = runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{withAmount}}})
	require.ErrorContains(t, err, "amount")
	_, err = runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{
		odsLeg(facade4wallet.WalletMoveCredit, dbo4wallet.BonusCurrency, 7, "wd-2-bonus", "withdrawal-bonus-forfeit"),
	}}})
	require.ErrorIs(t, err, facade4wallet.ErrIdempotencyConflict)
	writes, err = runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{forfeitLeg("grant-after")}}})
	require.ErrorIs(t, err, facade4wallet.ErrIdempotencyConflict, "a credit's receipt is not a forfeit")
	require.Zero(t, writes)
}

// Blocker 3: distinct keys must not share a receipt ("." is stored as "%2E").
func TestReview1_PercentKeysAreRefused(t *testing.T) {
	db := seedPlacement(t)
	_, err := runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{
		odsLeg(facade4wallet.WalletMoveCredit, dbo4wallet.USD, 1, "order.1", "credit"),
	}}})
	require.NoError(t, err)
	writes, err := runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{
		odsLeg(facade4wallet.WalletMoveCredit, dbo4wallet.USD, 1, "order%2E1", "credit"),
	}}})
	require.ErrorContains(t, err, "idempotencyKey")
	require.Zero(t, writes)

	ctx := odsCtx(t, db, "u-buyer")
	_, err = facade4wallet.CreditUserWallet(ctx, facade4wallet.WalletMoveRequest{Product: odsProduct, Currency: dbo4wallet.USD, Amount: 1, IdempotencyKey: "order%2E1", Operation: "credit"})
	require.ErrorContains(t, err, "idempotencyKey")
	require.NoError(t, db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		_, err = facade4wallet.UserWalletMoveApplied(c, tx, "u-buyer", "order%2E1")
		return nil
	}))
	require.ErrorContains(t, err, "idempotencyKey")
	for _, o := range []struct {
		m facade4wallet.ProviderOutflowMovement
		o facade4wallet.ProviderOutflow
	}{
		{facade4wallet.ProviderOutflowOut, facade4wallet.ProviderOutflow{Handle: "refund-provider:a%2Eb", Operation: "refund", Currency: dbo4wallet.USD, AmountMinor: 1}},
		{facade4wallet.ProviderOutflowBack, facade4wallet.ProviderOutflow{OutHandle: "refund-provider:a%2Eb", Operation: "refund", Currency: dbo4wallet.USD, AmountMinor: 1}},
	} {
		_, writes, err = outflow(t, db, o.m, o.o)
		require.ErrorContains(t, err, "andle", string(o.m))
		require.Zero(t, writes)
	}
}

// Blocker 4: only a provider back may own a back: receipt.
func TestReview1_BackPrefixIsReserved(t *testing.T) {
	db := seedPlacement(t)
	writes, err := runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{
		odsLeg(facade4wallet.WalletMoveCredit, dbo4wallet.USD, 1, "back:order-17", "credit"),
	}}})
	require.ErrorContains(t, err, "back:")
	require.Zero(t, writes)
	ctx := odsCtx(t, db, "u-buyer")
	_, err = facade4wallet.CreditUserWallet(ctx, facade4wallet.WalletMoveRequest{Product: odsProduct, Currency: dbo4wallet.USD, Amount: 1, IdempotencyKey: "back:order-17", Operation: "credit"})
	require.ErrorContains(t, err, "back:")
	_, err = facade4wallet.SpendFromUserWallet(ctx, facade4wallet.WalletMoveRequest{Product: odsProduct, Currency: dbo4wallet.USD, Amount: 1, IdempotencyKey: "back:order-17", Operation: "spend"})
	require.ErrorContains(t, err, "back:")
	_, err = facade4wallet.GrantPromoCredit(ctx, facade4wallet.GrantPromoCreditRequest{Product: "sneat", Currency: "EUR", Amount: 1, IdempotencyKey: "back:order-17",
		Source: dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op"}})
	require.ErrorContains(t, err, "back:")
	_, err = facade4wallet.PayFromWallet(ctx, facade4wallet.WalletPurchaseRequest{Product: odsProduct, Currency: dbo4wallet.USD, Price: 1, IdempotencyKey: "back:order-17"})
	require.ErrorContains(t, err, "back:")
}

// Blocker 4, data written before the prefix was reserved: an out whose back
// receipt is already taken is refused before it debits anything.
func TestReview1_OutRefusedWhenItsBackReceiptIsTaken(t *testing.T) {
	db := seedPlacement(t)
	require.NoError(t, db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return facade4wallet.InsertLegacyReceiptForTest(c, tx, "u-buyer", "back:order-17")
	}))
	_, writes, err := outflow(t, db, facade4wallet.ProviderOutflowOut, facade4wallet.ProviderOutflow{Handle: "order-17", Operation: "refund", Currency: dbo4wallet.USD, AmountMinor: 100})
	require.ErrorContains(t, err, "back:order-17")
	require.Zero(t, writes)
	require.Equal(t, 500, odsWallet(t, db, "u-buyer")["onedollarspot:USD"].Balance)
}

// Blocker 2: BONUS never pays a card-funded purchase.
func TestReview1_PurchaseRefusesBonus(t *testing.T) {
	db := seedPlacement(t)
	ctx := odsCtx(t, db, "u-buyer")
	for _, price := range []int{20, 40} {
		_, err := facade4wallet.PayFromWallet(ctx, facade4wallet.WalletPurchaseRequest{Product: odsProduct, Currency: dbo4wallet.BonusCurrency, Price: price, IdempotencyKey: "buy-bonus", Operation: "buy"})
		require.ErrorIs(t, err, dbo4wallet.ErrGameCurrencyNotAllowed, "price %d", price)
	}
	require.Equal(t, 30, odsWallet(t, db, "u-buyer")["onedollarspot:BONUS"].Balance)
}

var _ = facade.NewContextWithUserID
