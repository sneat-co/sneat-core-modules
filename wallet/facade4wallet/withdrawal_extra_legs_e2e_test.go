package facade4wallet_test

import (
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/facade4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
)

// Backend review (2026-12-04): the bonus forfeit is booked against the same
// wallet state as the USD reservation, in the same worker, so nothing that
// lands between them can add bonus to forfeit or spend the bonus first.

func reserveWithLegs(t *testing.T, db dal.DB, parts []facade4wallet.ServiceWithdrawalPart, extra ...facade4wallet.UserWalletLeg) ([]facade4wallet.UserWalletLegResult, int, error) {
	t.Helper()
	var res []facade4wallet.UserWalletLegResult
	writes, err := strictRun(t, db, "u-buyer", func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction) (err error) {
		res, err = facade4wallet.ApplyProductServiceWithdrawalsTx(ctx, tx, odsProduct, dbo4wallet.USD, parts, facade4wallet.ReserveServiceWithdrawal, extra...)
		return err
	})
	return res, writes, err
}

func TestWithdrawalExtraLegs_ForfeitWithReserve(t *testing.T) {
	db := seedPlacement(t) // USD 500, BONUS 30
	parts := []facade4wallet.ServiceWithdrawalPart{{OperationID: wdID("a"), AmountMinor: 300}}
	res, writes, err := reserveWithLegs(t, db, parts, forfeitLeg("wd-a-bonus"))
	require.NoError(t, err)
	require.Equal(t, []facade4wallet.UserWalletLegResult{{AmountMinor: 30}}, res)
	require.Equal(t, 2+2+1, writes, "part row and receipt, forfeit row and receipt, the user document once")
	w := odsWallet(t, db, "u-buyer")
	require.Equal(t, 200, w["onedollarspot:USD"].Balance)
	require.Zero(t, w["onedollarspot:BONUS"].Balance)
	require.True(t, applied(t, db, "u-buyer", wdID("a")+".reserve"))
	ops, _ := journalOps(t, db, "u-buyer")
	require.Contains(t, ops, "withdrawal-bonus-forfeit")

	// A grant after the withdrawal survives its replay, which reports the recorded amount.
	_, err = runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{
		odsLeg(facade4wallet.WalletMoveCredit, dbo4wallet.BonusCurrency, 5, "grant-after-wd", "bonus"),
	}}})
	require.NoError(t, err)
	res, writes, err = reserveWithLegs(t, db, parts, forfeitLeg("wd-a-bonus"))
	require.NoError(t, err)
	require.Equal(t, []facade4wallet.UserWalletLegResult{{AmountMinor: 30, Replayed: true}}, res)
	require.Zero(t, writes)
	require.Equal(t, 5, odsWallet(t, db, "u-buyer")["onedollarspot:BONUS"].Balance)
}

func TestWithdrawalExtraLegs_ForfeitOfNothingIsRecorded(t *testing.T) {
	db := seedPlacement(t)
	_, err := runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{
		odsLeg(facade4wallet.WalletMoveSpend, dbo4wallet.BonusCurrency, 30, "spend-all-bonus", "placement"),
	}}})
	require.NoError(t, err)
	parts := []facade4wallet.ServiceWithdrawalPart{{OperationID: wdID("b"), AmountMinor: 100}}
	res, writes, err := reserveWithLegs(t, db, parts, forfeitLeg("wd-b-bonus"))
	require.NoError(t, err)
	require.Equal(t, []facade4wallet.UserWalletLegResult{{}}, res)
	require.Equal(t, 2+1+1, writes, "part row and receipt, the forfeit receipt alone, the user document")
	_, err = runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{
		odsLeg(facade4wallet.WalletMoveCredit, dbo4wallet.BonusCurrency, 9, "grant-after-wd-b", "bonus"),
	}}})
	require.NoError(t, err)
	res, writes, err = reserveWithLegs(t, db, parts, forfeitLeg("wd-b-bonus"))
	require.NoError(t, err)
	require.Equal(t, []facade4wallet.UserWalletLegResult{{Replayed: true}}, res)
	require.Zero(t, writes)
	require.Equal(t, 9, odsWallet(t, db, "u-buyer")["onedollarspot:BONUS"].Balance)
}

func TestWithdrawalExtraLegs_AllOrNothing(t *testing.T) {
	db := seedPlacement(t)
	parts := []facade4wallet.ServiceWithdrawalPart{{OperationID: wdID("c"), AmountMinor: 300}}
	// The extra legs see the wallet after the parts: 500 - 300 leaves 200.
	_, writes, err := reserveWithLegs(t, db, parts, odsLeg(facade4wallet.WalletMoveSpend, dbo4wallet.USD, 250, "fee-c", "withdrawal-fee"))
	require.ErrorIs(t, err, facade4wallet.ErrInsufficientFunds)
	require.Zero(t, writes)
	// A refused part refuses the legs too.
	_, writes, err = reserveWithLegs(t, db, []facade4wallet.ServiceWithdrawalPart{{OperationID: wdID("c"), AmountMinor: 600}}, forfeitLeg("wd-c-bonus"))
	require.ErrorIs(t, err, facade4wallet.ErrInsufficientFunds)
	require.Zero(t, writes)
	require.Equal(t, 30, odsWallet(t, db, "u-buyer")["onedollarspot:BONUS"].Balance)

	// A leg on the parts' own wallet is staged once with them.
	res, writes, err := reserveWithLegs(t, db, parts, odsLeg(facade4wallet.WalletMoveSpend, dbo4wallet.USD, 200, "fee-c", "withdrawal-fee"), forfeitLeg("wd-c-bonus"))
	require.NoError(t, err)
	require.Equal(t, []facade4wallet.UserWalletLegResult{{AmountMinor: 200}, {AmountMinor: 30}}, res)
	require.Equal(t, 2*3+1, writes)
	w := odsWallet(t, db, "u-buyer")
	require.Zero(t, w["onedollarspot:USD"].Balance)
	require.Zero(t, w["onedollarspot:BONUS"].Balance)
}

func TestWithdrawalExtraLegs_Refusals(t *testing.T) {
	db := seedPlacement(t)
	parts := []facade4wallet.ServiceWithdrawalPart{{OperationID: wdID("d"), AmountMinor: 1}}
	bad := odsLeg(0, dbo4wallet.USD, 1, "k", "op")
	_, writes, err := reserveWithLegs(t, db, parts, bad)
	require.ErrorContains(t, err, "kind")
	require.Zero(t, writes)
	_, writes, err = reserveWithLegs(t, db, parts, forfeitLeg("same"), forfeitLeg("same"))
	require.ErrorContains(t, err, "used twice")
	require.Zero(t, writes)
	// The same key with a different leg conflicts, and moves no part.
	_, _, err = reserveWithLegs(t, db, parts, odsLeg(facade4wallet.WalletMoveSpend, dbo4wallet.BonusCurrency, 1, "fee-d", "fee"))
	require.NoError(t, err)
	_, writes, err = reserveWithLegs(t, db, []facade4wallet.ServiceWithdrawalPart{{OperationID: wdID("e"), AmountMinor: 1}},
		odsLeg(facade4wallet.WalletMoveCredit, dbo4wallet.BonusCurrency, 1, "fee-d", "fee"))
	require.ErrorIs(t, err, facade4wallet.ErrIdempotencyConflict)
	require.Zero(t, writes)
}
