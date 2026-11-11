package facade4wallet

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func TestDirectPaymentRequest_Validate(t *testing.T) {
	base := DirectPaymentRequest{Currency: "EUR", Amount: 10, AppPlatform: "web", AppID: "committed"}
	cases := []struct {
		name    string
		mutate  func(*DirectPaymentRequest)
		wantErr bool
	}{
		{"valid", func(*DirectPaymentRequest) {}, false},
		{"no-currency", func(r *DirectPaymentRequest) { r.Currency = "" }, true},
		{"zero-amount", func(r *DirectPaymentRequest) { r.Amount = 0 }, true},
		{"negative-amount", func(r *DirectPaymentRequest) { r.Amount = -1 }, true},
		{"no-platform", func(r *DirectPaymentRequest) { r.AppPlatform = "" }, true},
		{"no-appID", func(r *DirectPaymentRequest) { r.AppID = "" }, true},
		{"scoped-currency-rejected", func(r *DirectPaymentRequest) { r.Currency = "committedme:EUR" }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := base
			tc.mutate(&r)
			if err := r.Validate(); (err != nil) != tc.wantErr {
				t.Fatalf("Validate() err=%v wantErr=%v", err, tc.wantErr)
			}
		})
	}
}

func TestRecordDirectPayment_PublicAPI(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 500)
	orig := dal4userus.RunUserWorker
	defer func() { dal4userus.RunUserWorker = orig }()
	dal4userus.RunUserWorker = func(ctx facade.ContextWithUser, mustExist bool, worker func(facade.ContextWithUser, dal.ReadwriteTransaction, *dal4userus.UserWorkerParams) error) error {
		return db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
			return worker(facade.NewContextWithUser(c, ctx.User()), tx, params)
		})
	}
	fctx := facade.NewContextWithUserID(context.Background(), "u1")
	if _, err := RecordDirectPayment(fctx, DirectPaymentRequest{Currency: "EUR", Amount: 120, AppPlatform: "web", AppID: "committed"}); err != nil {
		t.Fatalf("RecordDirectPayment: %v", err)
	}
	// validation error path
	if _, err := RecordDirectPayment(fctx, DirectPaymentRequest{Amount: 1}); err == nil {
		t.Fatal("want validation error")
	}
	// worker-error path: fault the tx so recordDirectPaymentTx returns an error.
	boom := errors.New("worker boom")
	dal4userus.RunUserWorker = func(ctx facade.ContextWithUser, mustExist bool, worker func(facade.ContextWithUser, dal.ReadwriteTransaction, *dal4userus.UserWorkerParams) error) error {
		return db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
			return worker(facade.NewContextWithUser(c, ctx.User()), &faultyTx{ReadwriteTransaction: tx, failInsertMulti: boom}, params)
		})
	}
	if _, err := RecordDirectPayment(fctx, DirectPaymentRequest{Currency: "EUR", Amount: 5, AppPlatform: "web", AppID: "committed"}); !errors.Is(err, boom) {
		t.Fatalf("want worker boom, got %v", err)
	}
}

func TestRecordDirectPaymentTx_InsertMultiError(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 500)
	boom := errors.New("insertmulti boom")
	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, e := recordDirectPaymentTx(ctx, &faultyTx{ReadwriteTransaction: tx, failInsertMulti: boom}, params,
			DirectPaymentRequest{Currency: "EUR", Amount: 10, AppPlatform: "web", AppID: "committed"})
		return e
	})
	if !errors.Is(err, boom) {
		t.Fatalf("want insertmulti boom, got %v", err)
	}
}

func TestRecordDirectPaymentTx_InsertsLinkedPair(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 500)
	req := DirectPaymentRequest{
		Operation:   "donation",
		Currency:    "EUR",
		Amount:      120,
		AppPlatform: "web",
		AppID:       "committed",
	}
	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, e := recordDirectPaymentTx(ctx, tx, params, req)
		return e
	})
	if err != nil {
		t.Fatalf("recordDirectPaymentTx: %v", err)
	}
}

func TestNewDirectPaymentEntry_CreditAndDebit(t *testing.T) {
	req := DirectPaymentRequest{Operation: "donation", Currency: "EUR", Amount: 120, AppPlatform: "web", AppID: "committed"}
	now := seedParams("u1", "EUR", 0).Started

	creditDbo, creditEntry := newDirectPaymentEntry(dbo4wallet.TransactionTypeCredit, "u1", "id-credit", now, req, 120, 620)
	debitDbo, debitEntry := newDirectPaymentEntry(dbo4wallet.TransactionTypeDebit, "u1", "id-debit", now, req, -120, 500)

	if creditDbo.Amount != 120 || creditEntry.ID != "id-credit" {
		t.Fatalf("credit entry wrong: amount=%d id=%s", creditDbo.Amount, creditEntry.ID)
	}
	if debitDbo.Amount != -120 || debitEntry.ID != "id-debit" {
		t.Fatalf("debit entry wrong: amount=%d id=%s", debitDbo.Amount, debitEntry.ID)
	}
	if !creditDbo.CreatedAt.Equal(now) {
		t.Fatal("createdAt not set from the explicit clock")
	}
}
