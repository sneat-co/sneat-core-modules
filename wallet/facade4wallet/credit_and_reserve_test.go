package facade4wallet

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

func TestCombinedReturnAndOriginalCardReserve(t *testing.T) {
	exerciseCombinedReturn(t, sneatcoretesting.NewMemoryDB())
}

func exerciseCombinedReturn(t *testing.T, db dal.DB) {
	t.Helper()
	const payer = "pack-buyer"
	seedInvoiceUser(t, db, payer)
	ctx := invoiceContext(db, payer)
	req := WalletMoveRequest{Currency: "EUR", Amount: 1800, IdempotencyKey: "purchase-return-original", Operation: "purchase-return"}
	id := "wd_" + strings.Repeat("a", 64)
	run := func(req WalletMoveRequest, id string, readFault bool, insertFault int, after error) error {
		return db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
			if readFault {
				tx = serviceReceiptReadFault{tx}
			}
			if insertFault != 0 {
				tx = &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: insertFault}
			}
			if err := CreditAndReserveServiceWithdrawalTx(facade.NewContextWithUserID(c, payer), tx, req, id); err != nil {
				return err
			}
			return after
		})
	}
	wallet := func() dbo4wallet.WalletItem {
		t.Helper()
		u := dbo4userus.NewUserEntry(payer)
		require.NoError(t, db.Get(ctx, u.Record))
		return u.Data.Wallet["EUR"]
	}
	applyPhase := func(phase ServiceWithdrawalMovement) error {
		return db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
			return ApplyServiceWithdrawalTx(facade.NewContextWithUserID(c, payer), tx, id, req.Currency, int64(req.Amount), phase)
		})
	}
	require.Error(t, CreditAndReserveServiceWithdrawalTx(nil, nil, req, id))
	for _, edit := range []func(*WalletMoveRequest){
		func(r *WalletMoveRequest) { r.Amount = 0 },
		func(r *WalletMoveRequest) { r.Currency = "USD" },
		func(r *WalletMoveRequest) { r.Operation = "spend" },
		func(r *WalletMoveRequest) { r.IdempotencyKey = id + ".reserve" },
	} {
		bad := req
		edit(&bad)
		require.Error(t, run(bad, id, false, 0, nil))
	}
	require.Error(t, run(req, "malformed", false, 0, nil))
	require.ErrorIs(t, run(req, id, true, 0, nil), errInvoiceStore)
	for i := 1; i <= 4; i++ {
		require.Error(t, run(req, id, false, i, nil))
	}
	require.ErrorIs(t, run(req, id, false, 0, errInvoiceStore), errInvoiceStore)
	require.Equal(t, dbo4wallet.WalletItem{}, wallet())
	require.NoError(t, run(req, id, false, 0, nil))
	require.Equal(t, dbo4wallet.WalletItem{}, wallet())
	rows, err := ListUserTransactions(ctx, 10)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	for _, row := range rows {
		if row.Data.Type == dbo4wallet.TransactionTypeCredit {
			require.Equal(t, req.Amount, row.Data.Amount)
			require.Equal(t, req.Amount, row.Data.Balance)
			require.Equal(t, req.Operation, row.Data.Operation)
		} else {
			require.Equal(t, dbo4wallet.TransactionTypeDebit, row.Data.Type)
			require.Equal(t, -req.Amount, row.Data.Amount)
			require.Zero(t, row.Data.Balance)
			require.Equal(t, "service-withdrawal-reserve."+id, row.Data.Operation)
		}
	}
	require.ErrorIs(t, run(req, id, false, 0, nil), ErrAlreadyProcessed)
	require.ErrorIs(t, run(req, "wd_"+strings.Repeat("b", 64), false, 0, nil), ErrAlreadyProcessed)
	_, err = CreditUserWallet(ctx, req)
	require.ErrorIs(t, err, ErrAlreadyProcessed)
	require.NoError(t, applyPhase(ReserveServiceWithdrawal))
	require.NoError(t, applyPhase(BookServiceWithdrawal))
	require.NoError(t, applyPhase(ReverseServiceWithdrawal))
	require.NoError(t, applyPhase(ReverseServiceWithdrawal))
	require.Equal(t, dbo4wallet.WalletItem{Balance: 1800, CashIn: 1800, CashOut: 1800}, wallet())
	over := req
	over.Amount = math.MaxInt
	over.IdempotencyKey += "-overflow"
	require.Error(t, run(over, "wd_"+strings.Repeat("c", 64), false, 0, nil))
	require.Equal(t, dbo4wallet.WalletItem{Balance: 1800, CashIn: 1800, CashOut: 1800}, wallet())
}
