package facade4wallet_test

import (
	"testing"

	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/facade4wallet"
	"github.com/stretchr/testify/require"
)

// Codex review 2 of 76948d4 (2026-12-04).

// Blocker 1: a service-withdrawal phase key belongs to the withdrawal only.
func TestReview2_PhaseKeysAreReserved(t *testing.T) {
	db := seedPlacement(t)
	parts := []facade4wallet.ServiceWithdrawalPart{{OperationID: wdID("a"), AmountMinor: 100}}
	for _, phase := range []string{"reserve", "book", "release", "reverse"} {
		key := wdID("a") + "." + phase
		_, writes, err := reserveWithLegs(t, db, parts, odsLeg(facade4wallet.WalletMoveSpend, dbo4wallet.BonusCurrency, 1, key, "fee"))
		require.ErrorContains(t, err, "reserved", phase)
		require.Zero(t, writes, phase)
		_, err = facade4wallet.CreditUserWallet(odsCtx(t, db, "u-buyer"), facade4wallet.WalletMoveRequest{Product: odsProduct, Currency: dbo4wallet.USD, Amount: 1, IdempotencyKey: key, Operation: "credit"})
		require.ErrorContains(t, err, "reserved", phase)
	}
	require.Equal(t, 500, odsWallet(t, db, "u-buyer")["onedollarspot:USD"].Balance, "nothing was reserved")
}

// Blocker 2: a retried reservation moves no money through a leg it never had.
func TestReview2_NewLegOnReplayedReservationMovesNothing(t *testing.T) {
	db := seedPlacement(t)
	_, err := runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{
		odsLeg(facade4wallet.WalletMoveSpend, dbo4wallet.BonusCurrency, 30, "spend-all-bonus", "placement"),
	}}})
	require.NoError(t, err)
	parts := []facade4wallet.ServiceWithdrawalPart{{OperationID: wdID("b"), AmountMinor: 100}}
	_, _, err = reserveWithLegs(t, db, parts) // no forfeit leg the first time
	require.NoError(t, err)
	_, err = runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{
		odsLeg(facade4wallet.WalletMoveCredit, dbo4wallet.BonusCurrency, 9, "grant-between", "bonus"),
	}}})
	require.NoError(t, err)

	res, writes, err := reserveWithLegs(t, db, parts, forfeitLeg("wd-b-bonus"))
	require.NoError(t, err)
	require.Equal(t, []facade4wallet.UserWalletLegResult{{}}, res, "recorded at 0: it forfeits nothing")
	require.Equal(t, 1, writes, "the forfeit receipt only")
	require.Equal(t, 9, odsWallet(t, db, "u-buyer")["onedollarspot:BONUS"].Balance)
	require.True(t, applied(t, db, "u-buyer", "forfeit:wd-b-bonus"))

	_, writes, err = reserveWithLegs(t, db, parts, odsLeg(facade4wallet.WalletMoveSpend, dbo4wallet.BonusCurrency, 1, "late-fee", "fee"))
	require.ErrorIs(t, err, facade4wallet.ErrIdempotencyConflict)
	require.Zero(t, writes)
	_, writes, err = reserveWithLegs(t, db, parts, odsLeg(facade4wallet.WalletMoveCredit, dbo4wallet.BonusCurrency, 1, "late-credit", "bonus"))
	require.ErrorIs(t, err, facade4wallet.ErrIdempotencyConflict)
	require.Zero(t, writes)
}

// Blocker 3: forfeit keys carry the forfeit: prefix, and only forfeits do.
func TestReview2_ForfeitPrefix(t *testing.T) {
	db := seedPlacement(t) // BONUS 30
	_, err := runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{
		odsLeg(facade4wallet.WalletMoveSpend, dbo4wallet.BonusCurrency, 5, "forfeit:req-1", "withdrawal-bonus-forfeit"),
	}}})
	require.ErrorContains(t, err, "forfeit:", "a fixed spend may not take a forfeit key")
	_, err = facade4wallet.SpendFromUserWallet(odsCtx(t, db, "u-buyer"), facade4wallet.WalletMoveRequest{Product: odsProduct, Currency: dbo4wallet.BonusCurrency, Amount: 5, IdempotencyKey: "forfeit:req-1", Operation: "withdrawal-bonus-forfeit"})
	require.ErrorContains(t, err, "forfeit:")

	unprefixed := forfeitLeg("req-1")
	unprefixed.IdempotencyKey = "req-1"
	_, err = runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{unprefixed}}})
	require.ErrorContains(t, err, "forfeit:", "a forfeit must use the prefix")

	res, _, err := reserveWithLegs(t, db, []facade4wallet.ServiceWithdrawalPart{{OperationID: wdID("c"), AmountMinor: 1}}, forfeitLeg("req-1"))
	require.NoError(t, err)
	require.Equal(t, []facade4wallet.UserWalletLegResult{{AmountMinor: 30}}, res)
	require.Zero(t, odsWallet(t, db, "u-buyer")["onedollarspot:BONUS"].Balance)
}
