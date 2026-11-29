package facade4wallet

import (
	"context"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

type serviceReceiptReadFault struct{ dal.ReadwriteTransaction }

func (tx serviceReceiptReadFault) Get(ctx context.Context, r record.Record) error {
	if r.Key().Collection() == IdempotencyKeysCollection {
		return errInvoiceStore
	}
	return tx.ReadwriteTransaction.Get(ctx, r)
}

func TestServiceOriginalPaymentWithdrawal(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	const payer = "service-payer"
	seedInvoiceUser(t, db, payer)
	ctx := invoiceContext(db, payer)
	op := "wd_" + strings.Repeat("a", 64)
	apply := func(id, currency string, amount int64, phase ServiceWithdrawalMovement, fault string) error {
		return db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
			switch fault {
			case "read":
				tx = serviceReceiptReadFault{tx}
			case "ledger":
				tx = &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 1}
			case "marker":
				tx = &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 2}
			}
			err := ApplyProductServiceWithdrawalTx(facade.NewContextWithUserID(c, payer), tx, "sneat", id, currency, amount, phase)
			if err == nil && fault == "rollback" {
				return errInvoiceStore
			}
			return err
		})
	}
	checkWallet := func(want dbo4wallet.WalletItem) {
		t.Helper()
		u := dbo4userus.NewUserEntry(payer)
		if err := db.Get(ctx, u.Record); err != nil {
			t.Fatal(err)
		}
		if got := u.Data.Wallet["sneat:EUR"]; !reflect.DeepEqual(got, want) {
			t.Fatalf("wallet=%+v want=%+v", got, want)
		}
	}
	phaseOK := func(id string, p ServiceWithdrawalMovement) {
		t.Helper()
		for i := 0; i < 2; i++ {
			if err := apply(id, "EUR", 1800, p, ""); err != nil {
				t.Fatalf("%s: %v", p, err)
			}
		}
	}
	if err := ApplyProductServiceWithdrawalTx(nil, nil, "sneat", op, "EUR", 1800, ReserveServiceWithdrawal); err == nil {
		t.Fatal("accepted missing transaction")
	}
	if err := apply(op, "EUR", 1800, ReserveServiceWithdrawal, ""); !errors.Is(err, ErrInsufficientFunds) {
		t.Fatal(err)
	}
	req := WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 1800, IdempotencyKey: "pack-return", Operation: "return"}
	if _, err := CreditUserWallet(ctx, req); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id, currency string
		amount       int64
		phase        ServiceWithdrawalMovement
	}{
		{"bad", "EUR", 1800, ReserveServiceWithdrawal}, {op, "XTR", 1800, ReserveServiceWithdrawal}, {op, "EUR", 0, ReserveServiceWithdrawal},
		{op, "EUR", 1800, "unknown"}, {op, "EUR", 1800, BookServiceWithdrawal}, {op, "EUR", 1801, ReserveServiceWithdrawal},
	} {
		if err := apply(tc.id, tc.currency, tc.amount, tc.phase, ""); err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
	for _, fault := range []string{"read", "ledger", "marker", "rollback"} {
		if err := apply(op, "EUR", 1800, ReserveServiceWithdrawal, fault); err == nil {
			t.Fatalf("%s succeeded", fault)
		}
		checkWallet(dbo4wallet.WalletItem{Balance: 1800})
	}
	phaseOK(op, ReserveServiceWithdrawal)
	checkWallet(dbo4wallet.WalletItem{})
	if _, err := SpendFromUserWallet(ctx, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 1, IdempotencyKey: "other-spend"}); !errors.Is(err, ErrInsufficientFunds) {
		t.Fatal(err)
	}
	if err := apply(op, "EUR", 1700, ReserveServiceWithdrawal, ""); err == nil {
		t.Fatal("accepted changed amount")
	}
	if err := apply(op, "USD", 1800, ReleaseServiceWithdrawal, ""); err == nil {
		t.Fatal("accepted different currency")
	}
	if err := apply(op, "EUR", 1800, ReverseServiceWithdrawal, ""); err == nil {
		t.Fatal("unbooked reversal")
	}
	phaseOK(op, BookServiceWithdrawal)
	if err := apply(op, "EUR", 1800, ReserveServiceWithdrawal, ""); err == nil {
		t.Fatal("accepted reserve after booking")
	}
	checkWallet(dbo4wallet.WalletItem{CashOut: 1800, ServiceNetOutMinor: 1800})
	if err := apply(op, "EUR", 1800, ReleaseServiceWithdrawal, ""); err == nil {
		t.Fatal("released booked outflow")
	}
	phaseOK(op, ReverseServiceWithdrawal)
	if err := apply(op, "EUR", 1800, BookServiceWithdrawal, ""); err == nil {
		t.Fatal("accepted book after reversal")
	}
	checkWallet(dbo4wallet.WalletItem{Balance: 1800, CashIn: 1800, CashOut: 1800})
	if _, err := WithdrawFromUserWallet(ctx, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 1, IdempotencyKey: "topup"}); !errors.Is(err, ErrWithdrawalExceedsPaidIn) {
		t.Fatal(err)
	}
	second := "wd_" + strings.Repeat("b", 64)
	phaseOK(second, ReserveServiceWithdrawal)
	phaseOK(second, ReleaseServiceWithdrawal)
	if err := apply(second, "EUR", 1800, ReserveServiceWithdrawal, ""); err == nil {
		t.Fatal("accepted reserve after release")
	}
	if err := apply(second, "EUR", 1800, BookServiceWithdrawal, ""); err == nil {
		t.Fatal("book after release")
	}
	checkWallet(dbo4wallet.WalletItem{Balance: 1800, CashIn: 1800, CashOut: 1800})
}

func TestServiceWithdrawalOverflow(t *testing.T) {
	for _, tc := range []struct {
		w dbo4wallet.WalletItem
		p ServiceWithdrawalMovement
	}{
		{dbo4wallet.WalletItem{CashOut: math.MaxInt}, BookServiceWithdrawal},
		{dbo4wallet.WalletItem{Balance: math.MaxInt}, ReleaseServiceWithdrawal},
		{dbo4wallet.WalletItem{CashIn: math.MaxInt, ServiceNetOutMinor: 1800}, ReverseServiceWithdrawal},
	} {
		phases := map[ServiceWithdrawalMovement]bool{ReserveServiceWithdrawal: true, BookServiceWithdrawal: tc.p == ReverseServiceWithdrawal}
		if err := applyServiceWithdrawalMovement(&tc.w, 1800, tc.p, phases); err == nil {
			t.Fatalf("accepted overflowing %s", tc.p)
		}
	}
}
