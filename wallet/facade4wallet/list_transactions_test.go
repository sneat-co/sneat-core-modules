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

func seedTxn(t *testing.T, db dal.DB, userID string, amount int, at time.Time) {
	t.Helper()
	dbo := &dbo4wallet.WalletTransactionDbo{Type: dbo4wallet.TransactionTypeCredit, Currency: "EUR", Amount: amount, Balance: amount}
	dbo.CreatedAt = at
	entry := dal4wallet.NewTransactionEntry(userID, dal4wallet.NewTransactionID(at), dbo)
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, entry.Record)
	}); err != nil {
		t.Fatalf("seed txn: %v", err)
	}
}

func withDB(db dal.DB, err error) func() {
	orig := facade.GetSneatDB
	facade.GetSneatDB = func(context.Context) (dal.DB, error) { return db, err }
	return func() { facade.GetSneatDB = orig }
}

func TestListUserTransactions_NewestFirstAndLimit(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	base := time.Date(2026, 7, 18, 12, 0, 0, 0, time.UTC)
	seedTxn(t, db, "u1", 100, base)
	seedTxn(t, db, "u1", 200, base.Add(time.Minute))
	seedTxn(t, db, "u1", 300, base.Add(2*time.Minute))
	defer withDB(db, nil)()
	fctx := facade.NewContextWithUserID(context.Background(), "u1")

	all, err := ListUserTransactions(fctx, 0) // 0 → default limit
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("want 3, got %d", len(all))
	}
	if all[0].Data.Amount != 300 || all[1].Data.Amount != 200 || all[2].Data.Amount != 100 {
		t.Fatalf("not newest-first: %d, %d, %d", all[0].Data.Amount, all[1].Data.Amount, all[2].Data.Amount)
	}

	top2, err := ListUserTransactions(fctx, 2)
	if err != nil {
		t.Fatalf("list limit: %v", err)
	}
	if len(top2) != 2 || top2[0].Data.Amount != 300 || top2[1].Data.Amount != 200 {
		t.Fatalf("limit wrong: %+v", top2)
	}
}

func TestListUserTransactions_Empty(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	defer withDB(db, nil)()
	fctx := facade.NewContextWithUserID(context.Background(), "u-none")
	got, err := ListUserTransactions(fctx, 10)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("want empty, got %d", len(got))
	}
}

func TestListUserTransactions_DBError(t *testing.T) {
	defer withDB(nil, errors.New("no db"))()
	fctx := facade.NewContextWithUserID(context.Background(), "u1")
	if _, err := ListUserTransactions(fctx, 0); err == nil {
		t.Fatal("want db error")
	}
}

// faultyQueryDB is a dal.DB whose query execution fails, to exercise the
// ExecuteQuery error branch.
type faultyQueryDB struct {
	dal.DB
	err error
}

func (d faultyQueryDB) ExecuteQueryToRecordsReader(context.Context, dal.Query) (dal.RecordsReader, error) {
	return nil, d.err
}

func TestListUserTransactions_QueryError(t *testing.T) {
	defer withDB(faultyQueryDB{DB: sneatcoretesting.NewMemoryDB(), err: errors.New("query boom")}, nil)()
	fctx := facade.NewContextWithUserID(context.Background(), "u1")
	if _, err := ListUserTransactions(fctx, 0); err == nil {
		t.Fatal("want query error")
	}
}
