package facade4wallet

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
)

func seedNamedTxn(t *testing.T, db dal.DB, userID, txID, chargeID string, amount int) {
	t.Helper()
	dbo := &dbo4wallet.WalletTransactionDbo{Type: dbo4wallet.TransactionTypeCredit, Operation: "topup", Currency: "EUR", Amount: amount, ProviderPaymentChargeID: chargeID}
	dbo.CreatedAt = time.Date(2026, 7, 18, 9, 0, 0, 0, time.UTC)
	entry := dal4wallet.NewTransactionEntry(userID, txID, dbo)
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, entry.Record)
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
}

func TestGetUserTransaction(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedNamedTxn(t, db, "u1", "tx1", "pi_9", 1050)
	defer withDB(db, nil)()
	fctx := facade.NewContextWithUserID(context.Background(), "u1")

	got, err := GetUserTransaction(fctx, "tx1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Data.Amount != 1050 || got.Data.ProviderPaymentChargeID != "pi_9" {
		t.Fatalf("unexpected txn: %+v", got.Data)
	}
}

func TestGetUserTransaction_DBError(t *testing.T) {
	defer withDB(nil, errors.New("no db"))()
	fctx := facade.NewContextWithUserID(context.Background(), "u1")
	if _, err := GetUserTransaction(fctx, "tx1"); err == nil {
		t.Fatal("want db error")
	}
}

func TestMarkTransactionRefunded(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedNamedTxn(t, db, "u1", "tx1", "pi_9", 1050)
	defer withDB(db, nil)()
	fctx := facade.NewContextWithUserID(context.Background(), "u1")

	at := time.Date(2026, 7, 18, 12, 0, 0, 0, time.UTC)
	if err := MarkTransactionRefunded(fctx, "tx1", at); err != nil {
		t.Fatalf("mark: %v", err)
	}
	got, err := GetUserTransaction(fctx, "tx1")
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if !got.Data.IsRefunded || got.Data.RefundedAt == nil || !got.Data.RefundedAt.Equal(at) {
		t.Fatalf("not marked refunded: %+v", got.Data)
	}
}

func TestMarkTransactionRefunded_NotFound(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	defer withDB(db, nil)()
	fctx := facade.NewContextWithUserID(context.Background(), "u1")
	if err := MarkTransactionRefunded(fctx, "ghost", time.Now()); err == nil {
		t.Fatal("want not-found error")
	}
}

func TestMarkTransactionRefunded_DBError(t *testing.T) {
	defer withDB(nil, errors.New("no db"))()
	fctx := facade.NewContextWithUserID(context.Background(), "u1")
	if err := MarkTransactionRefunded(fctx, "tx1", time.Now()); err == nil {
		t.Fatal("want db error")
	}
}
