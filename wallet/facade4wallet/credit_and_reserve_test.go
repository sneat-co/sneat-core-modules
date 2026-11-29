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
	"github.com/strongo/random"
)

func TestCombinedReturnAndOriginalCardReserve(t *testing.T) {
	exerciseCombinedReturn(t, sneatcoretesting.NewMemoryDB(), false)
}

func exerciseCombinedReturn(t *testing.T, db dal.DB, verifyFirestoreOrder bool) {
	t.Helper()
	payer := "pack-buyer-" + random.ID(12)
	seedInvoiceUser(t, db, payer)
	ctx := invoiceContext(db, payer)
	_, _, err := TopupUserWallet(ctx, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 1700, PaymentProviderChargeID: "topup-" + payer, PaymentMode: PaymentModeTest})
	require.NoError(t, err)
	req := WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 1800, IdempotencyKey: "purchase-return-original", Operation: "purchase-return"}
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
		return u.Data.Wallet["sneat:EUR"]
	}
	applyPhase := func(phase ServiceWithdrawalMovement) error {
		return db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
			return ApplyProductServiceWithdrawalTx(facade.NewContextWithUserID(c, payer), tx, "sneat", id, req.Currency, int64(req.Amount), phase)
		})
	}
	starting := wallet()
	require.Equal(t, 1700, starting.CashIn)
	require.Equal(t, 1700, starting.Balance)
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
	require.Equal(t, starting, wallet())
	require.NoError(t, run(req, id, false, 0, nil))
	require.Equal(t, starting, wallet())
	rows, err := ListUserTransactions(ctx, 2)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	if verifyFirestoreOrder {
		require.Equal(t, dbo4wallet.TransactionTypeDebit, rows[0].Data.Type)
		require.Equal(t, dbo4wallet.TransactionTypeCredit, rows[1].Data.Type)
		latest, err := ListUserTransactions(ctx, 1)
		require.NoError(t, err)
		require.Equal(t, rows[0].ID, latest[0].ID)
	}
	for _, row := range rows {
		if row.Data.Type == dbo4wallet.TransactionTypeCredit {
			require.Equal(t, req.Amount, row.Data.Amount)
			require.Equal(t, starting.Balance+req.Amount, row.Data.Balance)
			require.Equal(t, req.Operation, row.Data.Operation)
		} else {
			require.Equal(t, dbo4wallet.TransactionTypeDebit, row.Data.Type)
			require.Equal(t, -req.Amount, row.Data.Amount)
			require.Equal(t, starting.Balance, row.Data.Balance)
			require.Equal(t, "service-withdrawal-reserve."+id, row.Data.Operation)
		}
	}
	require.ErrorIs(t, run(req, id, false, 0, nil), ErrCombinedReturnConflict)
	require.ErrorIs(t, run(req, "wd_"+strings.Repeat("b", 64), false, 0, nil), ErrCombinedReturnConflict)
	_, err = CreditUserWallet(ctx, req)
	require.ErrorIs(t, err, ErrAlreadyProcessed)
	require.NoError(t, applyPhase(ReserveServiceWithdrawal))
	require.NoError(t, applyPhase(BookServiceWithdrawal))
	require.NoError(t, applyPhase(ReverseServiceWithdrawal))
	require.NoError(t, applyPhase(ReverseServiceWithdrawal))
	reversed := wallet()
	require.Equal(t, starting.Balance+1800, reversed.Balance)
	require.Equal(t, starting.CashIn+1800, reversed.CashIn)
	require.Equal(t, 1800, reversed.CashOut)
	require.Zero(t, reversed.ServiceNetOutMinor)
	require.Equal(t, starting.WithdrawableCents(), reversed.WithdrawableCents())
	over := req
	over.Amount = math.MaxInt
	over.IdempotencyKey += "-overflow"
	require.Error(t, run(over, "wd_"+strings.Repeat("c", 64), false, 0, nil))
	require.Equal(t, reversed, wallet())

	// A wallet-only return cannot later authorize a card withdrawal.
	standalone := req
	standalone.IdempotencyKey += "-standalone"
	standalone.Amount = 500
	_, err = CreditUserWallet(ctx, standalone)
	require.NoError(t, err)
	standalone.Amount = 1800
	freshID := "wd_" + strings.Repeat("d", 64)
	require.ErrorIs(t, run(standalone, freshID, false, 0, nil), ErrCombinedReturnConflict)
	// An independent reservation cannot be adopted as a purchase return.
	id = freshID
	require.NoError(t, applyPhase(ReserveServiceWithdrawal))
	standalone.IdempotencyKey += "-unseen"
	require.ErrorIs(t, run(standalone, id, false, 0, nil), ErrCombinedReturnConflict)
	require.NoError(t, applyPhase(ReleaseServiceWithdrawal))
	require.Equal(t, reversed.Balance+500, wallet().Balance)
}
