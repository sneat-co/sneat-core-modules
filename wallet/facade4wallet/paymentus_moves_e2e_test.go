package facade4wallet_test

import (
	"context"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/facade4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
)

// Paymentus's 1dollar.spot needs (2026-12-04): a batch reserve of a split
// card withdrawal, and provider outflows (outside refunds, disputes) of a
// service-funded pack. Both run under strictFirestoreTx: all reads first, no
// document or field path written twice.

func wdID(c string) string { return "wd_" + strings.Repeat(c, 64) }

func odsCtx(t *testing.T, db dal.DB, uid string) facade.ContextWithUser {
	return facade.NewContextWithUserID(facade.WithSneatDBProvider(t.Context(), func(context.Context) (dal.DB, error) { return db, nil }), uid)
}

// strictRun runs f in one strict transaction and returns its error and the
// number of documents written.
func strictRun(t *testing.T, db dal.DB, uid string, f func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction) error) (writes int, err error) {
	t.Helper()
	txErr := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		stx := &strictFirestoreTx{ReadwriteTransaction: tx, t: t, writtenPaths: make(map[string]string)}
		err = f(facade.NewContextWithUserID(c, uid), stx)
		writes = len(stx.writtenPaths)
		return err
	})
	if err == nil {
		err = txErr // a commit failure must not look like success
	}
	return writes, err
}

func reserveParts(t *testing.T, db dal.DB, movement facade4wallet.ServiceWithdrawalMovement, parts ...facade4wallet.ServiceWithdrawalPart) (int, error) {
	t.Helper()
	return strictRun(t, db, "u-buyer", func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction) error {
		_, err := facade4wallet.ApplyProductServiceWithdrawalsTx(ctx, tx, odsProduct, dbo4wallet.USD, parts, movement)
		return err
	})
}

func journalOps(t *testing.T, db dal.DB, uid string) (ops []string, amounts []int) {
	t.Helper()
	txns, err := facade4wallet.ListUserTransactions(odsCtx(t, db, uid), 0)
	require.NoError(t, err)
	for _, e := range txns {
		ops = append(ops, e.Data.Operation)
		amounts = append(amounts, e.Data.Amount)
	}
	return ops, amounts
}

func TestApplyProductServiceWithdrawalsTx_SplitReserve(t *testing.T) {
	db := seedPlacement(t) // u-buyer: USD 500 (CashIn 500), BONUS 30
	a, b, c := facade4wallet.ServiceWithdrawalPart{OperationID: wdID("a"), AmountMinor: 300}, facade4wallet.ServiceWithdrawalPart{OperationID: wdID("b"), AmountMinor: 150}, facade4wallet.ServiceWithdrawalPart{OperationID: wdID("c"), AmountMinor: 50}

	// The sum is checked: 300 + 150 + 100 > 500, so nothing is reserved.
	writes, err := reserveParts(t, db, facade4wallet.ReserveServiceWithdrawal, a, b, facade4wallet.ServiceWithdrawalPart{OperationID: wdID("d"), AmountMinor: 100})
	require.ErrorIs(t, err, facade4wallet.ErrInsufficientFunds)
	require.Zero(t, writes)

	writes, err = reserveParts(t, db, facade4wallet.ReserveServiceWithdrawal, a, b)
	require.NoError(t, err)
	require.Equal(t, 2*2+1, writes, "a journal row and a receipt per part; the user document once")
	require.Equal(t, dbo4wallet.WalletItem{Balance: 50, CashIn: 500}, odsWallet(t, db, "u-buyer")["onedollarspot:USD"])
	for _, p := range []facade4wallet.ServiceWithdrawalPart{a, b} {
		require.True(t, applied(t, db, "u-buyer", p.OperationID+".reserve"), "the per-part receipt of ApplyProductServiceWithdrawalTx")
	}
	ops, amounts := journalOps(t, db, "u-buyer")
	require.ElementsMatch(t, []string{"service-withdrawal-reserve." + a.OperationID, "service-withdrawal-reserve." + b.OperationID}, ops)
	require.ElementsMatch(t, []int{-300, -150}, amounts)

	// A full replay moves nothing; a partial one reserves only the new part.
	writes, err = reserveParts(t, db, facade4wallet.ReserveServiceWithdrawal, a, b)
	require.NoError(t, err)
	require.Zero(t, writes)
	writes, err = reserveParts(t, db, facade4wallet.ReserveServiceWithdrawal, a, c)
	require.NoError(t, err)
	require.Equal(t, 2+1, writes)
	require.Zero(t, odsWallet(t, db, "u-buyer")["onedollarspot:USD"].Balance)

	// Book stays per part, on the same receipts.
	_, err = strictRun(t, db, "u-buyer", func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction) error {
		return facade4wallet.ApplyProductServiceWithdrawalTx(ctx, tx, odsProduct, a.OperationID, dbo4wallet.USD, a.AmountMinor, facade4wallet.BookServiceWithdrawal)
	})
	require.NoError(t, err)
	// One part that may no longer reserve (a is booked) refuses the batch.
	writes, err = reserveParts(t, db, facade4wallet.ReserveServiceWithdrawal, a, facade4wallet.ServiceWithdrawalPart{OperationID: wdID("e"), AmountMinor: 1})
	require.ErrorContains(t, err, "reserve has already ended")
	require.Zero(t, writes)

	// Any movement may be batched: release b and c together.
	writes, err = reserveParts(t, db, facade4wallet.ReleaseServiceWithdrawal, b, c)
	require.NoError(t, err)
	require.Equal(t, 2*2+1, writes)
	require.Equal(t, dbo4wallet.WalletItem{Balance: 200, CashIn: 500, CashOut: 300, ServiceNetOutMinor: 300}, odsWallet(t, db, "u-buyer")["onedollarspot:USD"])
}

func outflow(t *testing.T, db dal.DB, movement facade4wallet.ProviderOutflowMovement, o facade4wallet.ProviderOutflow) (facade4wallet.ProviderOutflowResult, int, error) {
	t.Helper()
	var res facade4wallet.ProviderOutflowResult
	writes, err := strictRun(t, db, "u-buyer", func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction) (err error) {
		res, err = facade4wallet.ApplyProductProviderOutflowTx(ctx, tx, odsProduct, movement, o)
		return err
	})
	return res, writes, err
}

// The storage page's worked example: a $5 pack, $3 spent, a $5 dispute
// (debit 200, shortfall 300), then the dispute is won.
func TestApplyProductProviderOutflowTx_DisputeWorkedExample(t *testing.T) {
	db := seedPlacement(t)
	_, err := runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{
		odsLeg(facade4wallet.WalletMoveSpend, dbo4wallet.USD, 500, "reset", "reset"), // start from the page's numbers
		odsLeg(facade4wallet.WalletMoveCredit, dbo4wallet.USD, 500, "onedollarspot:pack-purchase:pi_1", "pack-purchase"),
		odsLeg(facade4wallet.WalletMoveSpend, dbo4wallet.USD, 300, "turns", "turns"),
	}}})
	require.NoError(t, err)
	wallet := func() dbo4wallet.WalletItem {
		w := odsWallet(t, db, "u-buyer")["onedollarspot:USD"]
		w.CashIn -= 500 // seedPlacement's top-up
		return w
	}
	require.Equal(t, dbo4wallet.WalletItem{Balance: 200}, wallet())

	out := facade4wallet.ProviderOutflow{Handle: "dispute-out:bGl2ZQ.YWNjdF8x.ZHVfMQ", Operation: "dispute", Currency: dbo4wallet.USD, AmountMinor: 500}
	res, writes, err := outflow(t, db, facade4wallet.ProviderOutflowOut, out)
	require.NoError(t, err)
	require.Equal(t, facade4wallet.ProviderOutflowResult{BalanceDebitMinor: 200, ShortfallMinor: 300}, res)
	require.Equal(t, 3, writes, "receipt, journal row, user document")
	require.Equal(t, dbo4wallet.WalletItem{CashOut: 500, ServiceNetOutMinor: 500}, wallet())

	res, writes, err = outflow(t, db, facade4wallet.ProviderOutflowOut, out)
	require.NoError(t, err)
	require.Equal(t, facade4wallet.ProviderOutflowResult{BalanceDebitMinor: 200, ShortfallMinor: 300, Replayed: true}, res)
	require.Zero(t, writes)

	changed := out
	changed.AmountMinor = 499
	_, writes, err = outflow(t, db, facade4wallet.ProviderOutflowOut, changed)
	require.ErrorIs(t, err, facade4wallet.ErrIdempotencyConflict)
	require.Zero(t, writes)

	back := facade4wallet.ProviderOutflow{Handle: "dispute-in:bGl2ZQ.YWNjdF8x.ZHVfMQ", OutHandle: out.Handle, Operation: "dispute", Currency: dbo4wallet.USD, AmountMinor: 500}
	res, writes, err = outflow(t, db, facade4wallet.ProviderOutflowBack, back)
	require.NoError(t, err)
	require.Equal(t, facade4wallet.ProviderOutflowResult{BalanceDebitMinor: 200, Reversed: true}, res)
	require.Equal(t, 3, writes)
	require.Equal(t, dbo4wallet.WalletItem{Balance: 200, CashIn: 500, CashOut: 500}, wallet())

	res, writes, err = outflow(t, db, facade4wallet.ProviderOutflowBack, back)
	require.NoError(t, err)
	require.Equal(t, facade4wallet.ProviderOutflowResult{BalanceDebitMinor: 200, Replayed: true, Reversed: true}, res)
	require.Zero(t, writes)

	ops, amounts := journalOps(t, db, "u-buyer")
	require.Equal(t, "dispute", ops[0], "newest first: the give-back")
	require.Equal(t, 200, amounts[0])
	require.Equal(t, "dispute", ops[1])
	require.Equal(t, -200, amounts[1])
}

func TestApplyProductProviderOutflowTx_RefundCoveredAndUncovered(t *testing.T) {
	db := seedPlacement(t) // Balance 500
	full := facade4wallet.ProviderOutflow{Handle: "refund-provider:a.b.cmVfMQ", Operation: "refund", Currency: dbo4wallet.USD, AmountMinor: 500}
	res, writes, err := outflow(t, db, facade4wallet.ProviderOutflowOut, full)
	require.NoError(t, err)
	require.Equal(t, facade4wallet.ProviderOutflowResult{BalanceDebitMinor: 500}, res)
	require.Equal(t, 3, writes)

	// Balance is now 0: the whole amount is shortfall and no journal row is written.
	empty := facade4wallet.ProviderOutflow{Handle: "refund-provider:a.b.cmVfMg", Operation: "refund", Currency: dbo4wallet.USD, AmountMinor: 100}
	res, writes, err = outflow(t, db, facade4wallet.ProviderOutflowOut, empty)
	require.NoError(t, err)
	require.Equal(t, facade4wallet.ProviderOutflowResult{ShortfallMinor: 100}, res)
	require.Equal(t, 2, writes, "receipt and user document; no journal row for T = 0")

	// The refund of the uncovered one failed: nothing to restore to Balance.
	back := facade4wallet.ProviderOutflow{Handle: "refund-reversed:" + empty.Handle, OutHandle: empty.Handle, Operation: "refund", Currency: dbo4wallet.USD, AmountMinor: 100}
	res, writes, err = outflow(t, db, facade4wallet.ProviderOutflowBack, back)
	require.NoError(t, err)
	require.Equal(t, facade4wallet.ProviderOutflowResult{Reversed: true}, res)
	require.Equal(t, 2, writes)
	require.Equal(t, dbo4wallet.WalletItem{CashIn: 600, CashOut: 600, ServiceNetOutMinor: 500}, odsWallet(t, db, "u-buyer")["onedollarspot:USD"])

	// A give-back that does not match its out is refused.
	for name, mutate := range map[string]func(*facade4wallet.ProviderOutflow){
		"amount":    func(o *facade4wallet.ProviderOutflow) { o.AmountMinor = 400 },
		"operation": func(o *facade4wallet.ProviderOutflow) { o.Operation = "dispute" },
		"not an out": func(o *facade4wallet.ProviderOutflow) {
			o.OutHandle = "reset" // an ordinary move's receipt
		},
	} {
		wrong := facade4wallet.ProviderOutflow{Handle: "refund-reversed:" + full.Handle, OutHandle: full.Handle, Operation: "refund", Currency: dbo4wallet.USD, AmountMinor: 500}
		mutate(&wrong)
		if name == "not an out" {
			_, err = runMoves(t, db, []facade4wallet.UserWalletMove{{UserID: "u-buyer", Legs: []facade4wallet.UserWalletLeg{odsLeg(facade4wallet.WalletMoveCredit, dbo4wallet.USD, 500, "reset", "reset")}}})
			require.NoError(t, err)
		}
		_, writes, err = outflow(t, db, facade4wallet.ProviderOutflowBack, wrong)
		require.ErrorContains(t, err, "does not match its outflow", name)
		require.Zero(t, writes, name)
	}
}

// One out has at most one back: core keys the back's receipt on its out, so a
// second back under another caller handle is a replay and moves nothing, even
// while other outflows keep ServiceNetOutMinor high enough to absorb it.
func TestApplyProductProviderOutflowTx_OneBackPerOut(t *testing.T) {
	db := seedPlacement(t) // Balance 500, CashIn 500
	for _, h := range []string{"refund-provider:a.b.cmVfMQ", "refund-provider:a.b.cmVfMg"} {
		_, _, err := outflow(t, db, facade4wallet.ProviderOutflowOut, facade4wallet.ProviderOutflow{Handle: h, Operation: "refund", Currency: dbo4wallet.USD, AmountMinor: 100})
		require.NoError(t, err)
	}
	require.Equal(t, dbo4wallet.WalletItem{Balance: 300, CashIn: 500, CashOut: 200, ServiceNetOutMinor: 200}, odsWallet(t, db, "u-buyer")["onedollarspot:USD"])

	back := facade4wallet.ProviderOutflow{Handle: "refund-reversed:first", OutHandle: "refund-provider:a.b.cmVfMQ", Operation: "refund", Currency: dbo4wallet.USD, AmountMinor: 100}
	res, _, err := outflow(t, db, facade4wallet.ProviderOutflowBack, back)
	require.NoError(t, err)
	require.Equal(t, facade4wallet.ProviderOutflowResult{BalanceDebitMinor: 100, Reversed: true}, res)

	back.Handle = "refund-reversed:second" // another caller handle for the same out
	res, writes, err := outflow(t, db, facade4wallet.ProviderOutflowBack, back)
	require.NoError(t, err)
	require.Equal(t, facade4wallet.ProviderOutflowResult{BalanceDebitMinor: 100, Replayed: true, Reversed: true}, res)
	require.Zero(t, writes)
	require.Equal(t, dbo4wallet.WalletItem{Balance: 400, CashIn: 600, CashOut: 200, ServiceNetOutMinor: 100}, odsWallet(t, db, "u-buyer")["onedollarspot:USD"], "restored once")

	// The same out with a different amount is a conflict, not a second back.
	back.AmountMinor = 50
	_, writes, err = outflow(t, db, facade4wallet.ProviderOutflowBack, back)
	require.ErrorIs(t, err, facade4wallet.ErrIdempotencyConflict)
	require.Zero(t, writes)
	require.True(t, applied(t, db, "u-buyer", "back:refund-provider:a.b.cmVfMQ"), "the back's receipt is keyed on its out")

	// An out may not take a handle in the back namespace.
	_, _, err = outflow(t, db, facade4wallet.ProviderOutflowOut, facade4wallet.ProviderOutflow{Handle: "back:x", Operation: "refund", Currency: dbo4wallet.USD, AmountMinor: 1})
	require.ErrorContains(t, err, "handle")
}

// A give-back may arrive before (or without) its out (sneat-co/backstage#864):
// core books the out and its back together, in one transaction, the out with
// balanceDebitMinor 0, so the wallet's Balance never dips and a parallel loss
// sees the real balance. A later out on that handle is a replay that debits
// nothing.
func TestApplyProductProviderOutflowTx_GiveBackWithoutOut(t *testing.T) {
	db := seedPlacement(t) // Balance 500, CashIn 500
	x := facade4wallet.ProviderOutflow{Handle: "refund-provider:a.b.eA", Operation: "refund", Currency: dbo4wallet.USD, AmountMinor: 300}
	back := facade4wallet.ProviderOutflow{Handle: "refund-reversed:x", OutHandle: x.Handle, Operation: "refund", Currency: dbo4wallet.USD, AmountMinor: 300}

	res, writes, err := outflow(t, db, facade4wallet.ProviderOutflowBack, back)
	require.NoError(t, err)
	require.Equal(t, facade4wallet.ProviderOutflowResult{Reversed: true}, res)
	require.Equal(t, 3, writes, "out receipt, back receipt, user document; no journal row")
	require.Equal(t, dbo4wallet.WalletItem{Balance: 500, CashIn: 800, CashOut: 300}, odsWallet(t, db, "u-buyer")["onedollarspot:USD"])
	require.True(t, applied(t, db, "u-buyer", x.Handle), "the out receipt is booked with the back")
	require.True(t, applied(t, db, "u-buyer", "back:"+x.Handle))
	ops, _ := journalOps(t, db, "u-buyer")
	require.NotContains(t, ops, "refund", "nothing moved on Balance")

	// A parallel loss on another handle, booked after the give-back, sees the
	// real balance: it debits all 500.
	y := facade4wallet.ProviderOutflow{Handle: "refund-provider:a.b.eQ", Operation: "refund", Currency: dbo4wallet.USD, AmountMinor: 500}
	res, _, err = outflow(t, db, facade4wallet.ProviderOutflowOut, y)
	require.NoError(t, err)
	require.Equal(t, facade4wallet.ProviderOutflowResult{BalanceDebitMinor: 500}, res)
	after := dbo4wallet.WalletItem{CashIn: 800, CashOut: 800, ServiceNetOutMinor: 500}
	require.Equal(t, after, odsWallet(t, db, "u-buyer")["onedollarspot:USD"])

	// The back is idempotent.
	res, writes, err = outflow(t, db, facade4wallet.ProviderOutflowBack, back)
	require.NoError(t, err)
	require.Equal(t, facade4wallet.ProviderOutflowResult{Replayed: true, Reversed: true}, res)
	require.Zero(t, writes)

	// The late out replays the synthesized receipt: it debits nothing.
	res, writes, err = outflow(t, db, facade4wallet.ProviderOutflowOut, x)
	require.NoError(t, err)
	require.Equal(t, facade4wallet.ProviderOutflowResult{ShortfallMinor: 300, Replayed: true, Reversed: true}, res)
	require.Zero(t, writes)
	require.Equal(t, after, odsWallet(t, db, "u-buyer")["onedollarspot:USD"])

	// A late out, or a repeated back, that disagrees with the booked pair is a conflict.
	for name, mutate := range map[string]func(*facade4wallet.ProviderOutflow){
		"amount":    func(o *facade4wallet.ProviderOutflow) { o.AmountMinor = 299 },
		"operation": func(o *facade4wallet.ProviderOutflow) { o.Operation = "dispute" },
	} {
		for _, m := range []facade4wallet.ProviderOutflowMovement{facade4wallet.ProviderOutflowOut, facade4wallet.ProviderOutflowBack} {
			o := x
			if m == facade4wallet.ProviderOutflowBack {
				o = back
			}
			mutate(&o)
			_, writes, err = outflow(t, db, m, o)
			require.ErrorIs(t, err, facade4wallet.ErrIdempotencyConflict, name, m)
			require.Zero(t, writes, name, m)
		}
	}
	require.Equal(t, after, odsWallet(t, db, "u-buyer")["onedollarspot:USD"])
}

// Out, back, then the out again: the replay reports the recorded debit and
// that the out was reversed; before the back it was not.
func TestApplyProductProviderOutflowTx_OutReplayReportsReversed(t *testing.T) {
	db := seedPlacement(t) // Balance 500
	out := facade4wallet.ProviderOutflow{Handle: "dispute-out:a.b.eg", Operation: "dispute", Currency: dbo4wallet.USD, AmountMinor: 200}
	res, _, err := outflow(t, db, facade4wallet.ProviderOutflowOut, out)
	require.NoError(t, err)
	require.Equal(t, facade4wallet.ProviderOutflowResult{BalanceDebitMinor: 200}, res)

	res, _, err = outflow(t, db, facade4wallet.ProviderOutflowOut, out)
	require.NoError(t, err)
	require.Equal(t, facade4wallet.ProviderOutflowResult{BalanceDebitMinor: 200, Replayed: true}, res, "not reversed yet")

	back := out
	back.Handle, back.OutHandle = "dispute-in:a.b.eg", out.Handle
	res, _, err = outflow(t, db, facade4wallet.ProviderOutflowBack, back)
	require.NoError(t, err)
	require.Equal(t, facade4wallet.ProviderOutflowResult{BalanceDebitMinor: 200, Reversed: true}, res)

	res, writes, err := outflow(t, db, facade4wallet.ProviderOutflowOut, out)
	require.NoError(t, err)
	require.Equal(t, facade4wallet.ProviderOutflowResult{BalanceDebitMinor: 200, Replayed: true, Reversed: true}, res)
	require.Zero(t, writes)
	require.Equal(t, dbo4wallet.WalletItem{Balance: 500, CashIn: 700, CashOut: 200}, odsWallet(t, db, "u-buyer")["onedollarspot:USD"])
}
