package facade4wallet_test

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/facade4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

// MoveUserWalletsTx runs inside a caller's Firestore transaction with no
// signed-in user (a payment webhook, a rotation task). Every test runs it under
// strictFirestoreTx, which fails on any read after a write and on any document
// or field path written twice.

const odsProduct = "onedollarspot"

func registerODS(t *testing.T) {
	t.Helper()
	require.NoError(t, dbo4wallet.RegisterScope(dbo4wallet.ScopeSpec{Product: odsProduct, Currencies: []string{dbo4wallet.USD, dbo4wallet.BonusCurrency}}))
}

func seedODSUser(t *testing.T, db dal.DB, uid string, usd, bonus int) {
	t.Helper()
	seedUser(t, db, uid)
	u := dbo4userus.NewUserEntry(uid)
	require.NoError(t, db.RunReadwriteTransaction(t.Context(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Get(ctx, u.Record); err != nil {
			return err
		}
		u.Data.Wallet = map[string]dbo4wallet.WalletItem{}
		if usd > 0 {
			u.Data.Wallet["onedollarspot:USD"] = dbo4wallet.WalletItem{Balance: usd, CashIn: usd}
		}
		if bonus > 0 {
			u.Data.Wallet["onedollarspot:BONUS"] = dbo4wallet.WalletItem{Balance: bonus}
		}
		return tx.Set(ctx, u.Record)
	}))
}

func odsLeg(kind facade4wallet.WalletMoveKind, currency string, amount int, key, op string) facade4wallet.UserWalletLeg {
	return facade4wallet.UserWalletLeg{Kind: kind, WalletMoveRequest: facade4wallet.WalletMoveRequest{
		Product: odsProduct, Currency: currency, Amount: amount, IdempotencyKey: key, Operation: op,
	}}
}

// runMoves runs MoveUserWalletsTx in one strict transaction and returns the
// number of documents it wrote.
func runMoves(t *testing.T, db dal.DB, moves []facade4wallet.UserWalletMove) (writes int, err error) {
	t.Helper()
	txErr := db.RunReadwriteTransaction(t.Context(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		stx := &strictFirestoreTx{ReadwriteTransaction: tx, t: t, writtenPaths: make(map[string]string)}
		err = facade4wallet.MoveUserWalletsTx(ctx, stx, moves)
		writes = len(stx.writtenPaths)
		return err
	})
	if err == nil {
		require.NoError(t, txErr)
	}
	return writes, err
}

func odsWallet(t *testing.T, db dal.DB, uid string) map[string]dbo4wallet.WalletItem {
	t.Helper()
	return readProductWallet(t, db, uid, odsProduct)
}

func applied(t *testing.T, db dal.DB, uid, key string) bool {
	t.Helper()
	var ok bool
	require.NoError(t, db.RunReadwriteTransaction(t.Context(), func(ctx context.Context, tx dal.ReadwriteTransaction) (err error) {
		ok, err = facade4wallet.UserWalletMoveApplied(ctx, tx, uid, key)
		return err
	}))
	return ok
}

func placementMoves() []facade4wallet.UserWalletMove {
	return []facade4wallet.UserWalletMove{
		{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{
			odsLeg(facade4wallet.WalletMoveSpend, dbo4wallet.USD, 100, "place-p1-usd", "placement"),
			odsLeg(facade4wallet.WalletMoveSpend, dbo4wallet.BonusCurrency, 20, "place-p1-bonus", "placement"),
		}},
		{UserID: "u-prev", Legs: []facade4wallet.UserWalletLeg{
			odsLeg(facade4wallet.WalletMoveCredit, dbo4wallet.USD, 80, "outbid-p0-usd", "outbid-refund"),
			odsLeg(facade4wallet.WalletMoveCredit, dbo4wallet.BonusCurrency, 10, "outbid-p0-bonus", "outbid-refund"),
		}},
	}
}

func seedPlacement(t *testing.T) dal.DB {
	t.Helper()
	registerODS(t)
	db := sneatcoretesting.NewMemoryDB()
	seedODSUser(t, db, "u-buyer", 500, 30)
	seedODSUser(t, db, "u-prev", 0, 0)
	return db
}

func TestMoveUserWalletsTx_TwoUsersUSDAndBonus(t *testing.T) {
	db := seedPlacement(t)
	writes, err := runMoves(t, db, placementMoves())
	require.NoError(t, err)
	require.Equal(t, 4*2+2, writes, "a journal entry and a marker per leg, one update per user")

	buyer, prev := odsWallet(t, db, "u-buyer"), odsWallet(t, db, "u-prev")
	require.Equal(t, dbo4wallet.WalletItem{Balance: 400, CashIn: 500}, buyer["onedollarspot:USD"])
	require.Equal(t, dbo4wallet.WalletItem{Balance: 10}, buyer["onedollarspot:BONUS"])
	require.Equal(t, dbo4wallet.WalletItem{Balance: 80}, prev["onedollarspot:USD"], "an internal credit never raises CashIn")
	require.Equal(t, dbo4wallet.WalletItem{Balance: 10}, prev["onedollarspot:BONUS"])

	for uid, keys := range map[string][]string{"u-buyer": {"place-p1-usd", "place-p1-bonus"}, "u-prev": {"outbid-p0-usd", "outbid-p0-bonus"}} {
		for _, k := range keys {
			require.True(t, applied(t, db, uid, k), "%s %s", uid, k)
		}
	}
	require.False(t, applied(t, db, "u-buyer", "outbid-p0-usd"), "markers are per user")

	ctx := facade.NewContextWithUserID(facade.WithSneatDBProvider(t.Context(), func(context.Context) (dal.DB, error) { return db, nil }), "u-prev")
	txns, err := facade4wallet.ListUserTransactions(ctx, 0)
	require.NoError(t, err)
	require.Len(t, txns, 2)
}

func TestMoveUserWalletsTx_OverdrawOnLastLegWritesNothing(t *testing.T) {
	db := seedPlacement(t)
	moves := placementMoves()
	moves = append(moves, facade4wallet.UserWalletMove{UserID: "u-third", Legs: []facade4wallet.UserWalletLeg{
		odsLeg(facade4wallet.WalletMoveSpend, dbo4wallet.BonusCurrency, 1, "third-bonus", "placement"),
	}})
	seedODSUser(t, db, "u-third", 0, 0)
	writes, err := runMoves(t, db, moves)
	require.True(t, errors.Is(err, facade4wallet.ErrInsufficientFunds), "err = %v", err)
	require.Zero(t, writes)
	require.Equal(t, 500, odsWallet(t, db, "u-buyer")["onedollarspot:USD"].Balance)
	require.False(t, applied(t, db, "u-buyer", "place-p1-usd"))
}

func TestMoveUserWalletsTx_LegsOnOneWalletApplyInOrder(t *testing.T) {
	db := seedPlacement(t)
	// 500 + 100 - 550 = 50: the credit funds the spend that follows it.
	writes, err := runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{
		odsLeg(facade4wallet.WalletMoveCredit, dbo4wallet.USD, 100, "c1", "refund"),
		odsLeg(facade4wallet.WalletMoveSpend, dbo4wallet.USD, 550, "s1", "placement"),
	}}})
	require.NoError(t, err)
	require.Equal(t, 2*2+1, writes)
	require.Equal(t, 50, odsWallet(t, db, "u-buyer")["onedollarspot:USD"].Balance)

	// Two spends of 30 against 50: the second overdraws, so neither moves.
	writes, err = runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{
		odsLeg(facade4wallet.WalletMoveSpend, dbo4wallet.USD, 30, "s2", "placement"),
		odsLeg(facade4wallet.WalletMoveSpend, dbo4wallet.USD, 30, "s3", "placement"),
	}}})
	require.ErrorIs(t, err, facade4wallet.ErrInsufficientFunds)
	require.Zero(t, writes)
	require.Equal(t, 50, odsWallet(t, db, "u-buyer")["onedollarspot:USD"].Balance)
}

func TestMoveUserWalletsTx_FullReplayIsNoOp(t *testing.T) {
	db := seedPlacement(t)
	_, err := runMoves(t, db, placementMoves())
	require.NoError(t, err)
	writes, err := runMoves(t, db, placementMoves())
	require.NoError(t, err)
	require.Zero(t, writes)
	require.Equal(t, 400, odsWallet(t, db, "u-buyer")["onedollarspot:USD"].Balance)
	require.Equal(t, 80, odsWallet(t, db, "u-prev")["onedollarspot:USD"].Balance)
}

func TestMoveUserWalletsTx_ReplayIsNoOpEvenAfterBalanceDropped(t *testing.T) {
	db := seedPlacement(t)
	_, err := runMoves(t, db, placementMoves())
	require.NoError(t, err)
	// Spend everything left, then replay the original spend: it already moved.
	_, err = runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{
		odsLeg(facade4wallet.WalletMoveSpend, dbo4wallet.USD, 400, "drain", "placement"),
	}}})
	require.NoError(t, err)
	writes, err := runMoves(t, db, placementMoves()[:1])
	require.NoError(t, err)
	require.Zero(t, writes)
	require.Zero(t, odsWallet(t, db, "u-buyer")["onedollarspot:USD"].Balance)
}

func TestMoveUserWalletsTx_PartialReplayAppliesOnlyNewLegs(t *testing.T) {
	db := seedPlacement(t)
	first := placementMoves()
	first[0].Legs = first[0].Legs[:1] // the USD spend only
	first = first[:1]
	_, err := runMoves(t, db, first)
	require.NoError(t, err)
	require.Equal(t, 400, odsWallet(t, db, "u-buyer")["onedollarspot:USD"].Balance)

	writes, err := runMoves(t, db, placementMoves())
	require.NoError(t, err)
	require.Equal(t, 3*2+2, writes, "three new legs; the replayed one writes nothing")
	buyer := odsWallet(t, db, "u-buyer")
	require.Equal(t, 400, buyer["onedollarspot:USD"].Balance, "the USD spend moved once")
	require.Equal(t, 10, buyer["onedollarspot:BONUS"].Balance)
	require.Equal(t, 80, odsWallet(t, db, "u-prev")["onedollarspot:USD"].Balance)
}

func TestMoveUserWalletsTx_SameKeyDifferentLegIsRefused(t *testing.T) {
	db := seedPlacement(t)
	_, err := runMoves(t, db, placementMoves())
	require.NoError(t, err)
	for name, mutate := range map[string]func(*facade4wallet.UserWalletLeg){
		"amount":    func(l *facade4wallet.UserWalletLeg) { l.Amount = 99 },
		"kind":      func(l *facade4wallet.UserWalletLeg) { l.Kind = facade4wallet.WalletMoveCredit },
		"currency":  func(l *facade4wallet.UserWalletLeg) { l.Currency = dbo4wallet.BonusCurrency },
		"operation": func(l *facade4wallet.UserWalletLeg) { l.Operation = "other" },
	} {
		moves := placementMoves()
		mutate(&moves[0].Legs[0])
		writes, err := runMoves(t, db, moves)
		require.ErrorIs(t, err, facade4wallet.ErrIdempotencyConflict, name)
		require.Zero(t, writes, name)
	}
	require.Equal(t, 400, odsWallet(t, db, "u-buyer")["onedollarspot:USD"].Balance)
}

// A leg's marker is the one CreditUserWallet / SpendFromUserWallet write, so a
// move already applied through the signed-in API replays as a no-op here.
func TestMoveUserWalletsTx_SharesMarkersWithSignedInMoves(t *testing.T) {
	db := seedPlacement(t)
	ctx := facade.NewContextWithUserID(facade.WithSneatDBProvider(t.Context(), func(context.Context) (dal.DB, error) { return db, nil }), "u-buyer")
	leg := odsLeg(facade4wallet.WalletMoveSpend, dbo4wallet.USD, 100, "place-p1-usd", "placement")
	_, err := facade4wallet.SpendFromUserWallet(ctx, leg.WalletMoveRequest)
	require.NoError(t, err)
	writes, err := runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{leg}}})
	require.NoError(t, err)
	require.Zero(t, writes)
	require.Equal(t, 400, odsWallet(t, db, "u-buyer")["onedollarspot:USD"].Balance)
}

func TestMoveUserWalletsTx_MissingUserWritesNothing(t *testing.T) {
	db := seedPlacement(t)
	moves := placementMoves()
	moves[1].UserID = "u-nobody"
	writes, err := runMoves(t, db, moves)
	require.ErrorContains(t, err, "failed to load user record")
	require.True(t, dalrecord.IsNotFound(err), "err = %v", err)
	require.Zero(t, writes)
}

// Founder, 2026-12-04: "zeroing bonus wallet should be valid debit operation -
// something like withdraw fee". At withdrawal 1dollar.spot forfeits the whole
// BONUS balance as an ordinary spend leg; it shows in the wallet history like
// any other spend, and BONUS itself never reaches a cash-out path.
func TestMoveUserWalletsTx_BonusForfeitAtWithdrawalIsAJournaledSpend(t *testing.T) {
	db := seedPlacement(t) // u-buyer: USD 500, BONUS 30
	forfeit := odsLeg(facade4wallet.WalletMoveSpend, dbo4wallet.BonusCurrency, 30, "wd-123-bonus-forfeit", "withdrawal-bonus-forfeit")
	writes, err := runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{forfeit}}})
	require.NoError(t, err)
	require.Equal(t, 2+1, writes)
	require.Equal(t, dbo4wallet.WalletItem{}, odsWallet(t, db, "u-buyer")["onedollarspot:BONUS"], "the bonus wallet is zeroed")
	require.True(t, applied(t, db, "u-buyer", "wd-123-bonus-forfeit"))

	ctx := facade.NewContextWithUserID(facade.WithSneatDBProvider(t.Context(), func(context.Context) (dal.DB, error) { return db, nil }), "u-buyer")
	txns, err := facade4wallet.ListUserTransactions(ctx, 0)
	require.NoError(t, err)
	require.Len(t, txns, 1)
	entry := txns[0].Data
	require.Equal(t, dbo4wallet.TransactionTypeDebit, entry.Type)
	require.Equal(t, "withdrawal-bonus-forfeit", entry.Operation)
	require.Equal(t, odsProduct, entry.Product)
	require.Equal(t, dbo4wallet.BonusCurrency, entry.Currency)
	require.Equal(t, -30, entry.Amount)
	require.Zero(t, entry.Balance)

	// Replaying the identical leg does not forfeit twice.
	writes, err = runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{forfeit}}})
	require.NoError(t, err)
	require.Zero(t, writes)

	// The caller contract: the forfeit amount is the balance read now, so a
	// retry recomputes it (0 here) and a 0 leg is refused. The caller checks
	// UserWalletMoveApplied first and omits the leg when it was applied or the
	// balance is 0.
	retry := forfeit
	retry.Amount = 0
	_, err = runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{retry}}})
	require.ErrorContains(t, err, "positive magnitude")
	// A bonus granted after the forfeit makes a recomputed retry a different
	// leg under the same key: refused, so the caller must check first.
	_, err = runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{
		odsLeg(facade4wallet.WalletMoveCredit, dbo4wallet.BonusCurrency, 5, "grant-after-wd", "bonus")}}})
	require.NoError(t, err)
	retry.Amount = 5
	_, err = runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{retry}}})
	require.ErrorIs(t, err, facade4wallet.ErrIdempotencyConflict)
	require.True(t, applied(t, db, "u-buyer", retry.IdempotencyKey), "the check the caller makes before building the leg")

	// BONUS never leaves through a cash-out path.
	_, err = facade4wallet.WithdrawFromUserWallet(ctx, facade4wallet.WalletMoveRequest{Product: odsProduct, Currency: dbo4wallet.BonusCurrency, Amount: 1, IdempotencyKey: "wd-bonus", Operation: "withdraw"})
	require.ErrorIs(t, err, dbo4wallet.ErrGameCurrencyNotAllowed)
}
