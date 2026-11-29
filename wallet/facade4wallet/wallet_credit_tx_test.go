package facade4wallet

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func TestCreditUserWalletTxRollbackAndReplay(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	const userID = "payer"
	seedInvoiceUser(t, db, userID)
	req := WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 1800, IdempotencyKey: "return:sale1", Operation: "return"}
	abort := errors.New("purchase close failed")
	credit := func(after error) error {
		return db.RunReadwriteTransaction(t.Context(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			if _, err := CreditUserWalletTx(facade.NewContextWithUserID(ctx, userID), tx, req); err != nil {
				return err
			}
			return after
		})
	}
	check := func(want int) {
		t.Helper()
		u := dbo4userus.NewUserEntry(userID)
		if err := db.Get(t.Context(), u.Record); err != nil {
			t.Fatal(err)
		}
		w := u.Data.Wallet["sneat:EUR"]
		if w.Balance != want || w.CashIn != 0 || w.CashOut != 0 {
			t.Fatalf("wallet=%+v want=%d", w, want)
		}
	}
	if err := credit(abort); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	check(0)
	if err := credit(nil); err != nil {
		t.Fatal(err)
	}
	check(1800)
	if err := credit(nil); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatal(err)
	}
	if _, err := CreditUserWallet(invoiceContext(db, userID), req); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatal(err)
	}
	check(1800)
	req.IdempotencyKey = "overflow"
	req.Amount = math.MaxInt
	if err := credit(nil); err == nil {
		t.Fatal("overflow credit accepted")
	}
	check(1800)
	if _, err := CreditUserWalletTx(nil, nil, req); err == nil {
		t.Fatal("missing transaction accepted")
	}
}
