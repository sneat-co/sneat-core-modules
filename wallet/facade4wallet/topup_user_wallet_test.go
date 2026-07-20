package facade4wallet

import (
	"context"
	"errors"
	"testing"

	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
)

func TestTopupUserWalletRequest_Validate(t *testing.T) {
	base := TopupUserWalletRequest{Currency: "EUR", Amount: 100, PaymentProviderChargeID: "pp1"}
	cases := []struct {
		name    string
		mutate  func(*TopupUserWalletRequest)
		wantErr bool
	}{
		{"valid", func(*TopupUserWalletRequest) {}, false},
		{"no-currency", func(r *TopupUserWalletRequest) { r.Currency = "" }, true},
		{"zero-amount", func(r *TopupUserWalletRequest) { r.Amount = 0 }, true},
		{"no-charge-id", func(r *TopupUserWalletRequest) { r.PaymentProviderChargeID = "" }, true},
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

func runTopup(t *testing.T, db dal.DB, params *dal4userus.UserWorkerParams, req TopupUserWalletRequest) (id string, bal int, err error) {
	t.Helper()
	_ = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		fctx := facade.NewContextWithUserID(ctx, params.User.ID)
		id, bal, err = topupUserWalletTxWorker(fctx, tx, params, req)
		return err
	})
	return
}

func TestTopupWorker_CreditsAndDedups(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "", 0) // nil wallet → init path

	_, bal, err := runTopup(t, db, params, TopupUserWalletRequest{Currency: "EUR", Amount: 250, PaymentProviderChargeID: "pp1"})
	if err != nil || bal != 250 {
		t.Fatalf("topup: bal=%d err=%v", bal, err)
	}
	// Replay same PaymentProviderChargeID → dedup via LastTransaction.
	if _, _, err = runTopup(t, db, params, TopupUserWalletRequest{Currency: "EUR", Amount: 250, PaymentProviderChargeID: "pp1"}); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("provider replay: want ErrAlreadyProcessed, got %v", err)
	}
	// Replay same MessengerChargeID → dedup.
	params2 := seedParams("u2", "EUR", 0)
	params2.User.Data.Wallet["EUR"] = dbo4wallet.WalletItem{Balance: 10, LastTransaction: dbo4wallet.LastTransaction{MessengerChargeID: "mc1"}}
	if _, _, err = runTopup(t, db, params2, TopupUserWalletRequest{Currency: "EUR", Amount: 5, MessengerChargeID: "mc1"}); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("messenger replay: want ErrAlreadyProcessed, got %v", err)
	}
}

func TestTopupWorker_AccumulatesCashIn(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "", 0)
	if _, _, err := runTopup(t, db, params, TopupUserWalletRequest{Currency: "EUR", Amount: 250, PaymentProviderChargeID: "pp1"}); err != nil {
		t.Fatalf("first topup: %v", err)
	}
	if _, _, err := runTopup(t, db, params, TopupUserWalletRequest{Currency: "EUR", Amount: 150, PaymentProviderChargeID: "pp2"}); err != nil {
		t.Fatalf("second topup: %v", err)
	}
	item := params.User.Data.Wallet["EUR"]
	if item.Balance != 400 || item.CashIn != 400 {
		t.Fatalf("after two topups: balance=%d cashIn=%d, want 400/400", item.Balance, item.CashIn)
	}
}

func TestTopupWorker_BotPlatform(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	// BotPlatform set without BotCode → error.
	params := seedParams("u1", "EUR", 0)
	if _, _, err := runTopup(t, db, params, TopupUserWalletRequest{Currency: "EUR", Amount: 5, PaymentProviderChargeID: "pp1", BotPlatform: "telegram"}); err == nil {
		t.Fatal("want error for BotPlatform without BotCode")
	}
	// BotPlatform + BotCode → botcharges saved; a replay is then ErrAlreadyProcessed.
	params = seedParams("u1", "EUR", 0)
	if _, bal, err := runTopup(t, db, params, TopupUserWalletRequest{Currency: "EUR", Amount: 30, PaymentProviderChargeID: "pp9", BotPlatform: "telegram", BotCode: "committedbot"}); err != nil || bal != 30 {
		t.Fatalf("bot topup: bal=%d err=%v", bal, err)
	}
	// MessengerChargeID-only (no provider charge) → chargeID falls back to it.
	params = seedParams("u5", "EUR", 0)
	if _, bal, err := runTopup(t, db, params, TopupUserWalletRequest{Currency: "EUR", Amount: 7, MessengerChargeID: "mc5", BotPlatform: "telegram", BotCode: "committedbot"}); err != nil || bal != 7 {
		t.Fatalf("messenger-only bot topup: bal=%d err=%v", bal, err)
	}
}

func TestTopupWorker_ErrorBranches(t *testing.T) {
	ctx := context.Background()
	run := func(userID string, ftx func(dal.ReadwriteTransaction) dal.ReadwriteTransaction, req TopupUserWalletRequest) error {
		db := sneatcoretesting.NewMemoryDB()
		p := seedParams(userID, "EUR", 0)
		return db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
			_, _, e := topupUserWalletTxWorker(facade.NewContextWithUserID(c, userID), ftx(tx), p, req)
			return e
		})
	}
	// transaction insert error (the string-id insert line)
	if err := run("u1", func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
		return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 1}
	}, TopupUserWalletRequest{Currency: "EUR", Amount: 5, PaymentProviderChargeID: "pp1"}); err == nil {
		t.Fatal("want txn insert error")
	}
	// botcharges Exists error (non-NotFound)
	if err := run("u2", func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
		return &faultyTx{ReadwriteTransaction: tx, failExists: errors.New("exists boom")}
	}, TopupUserWalletRequest{Currency: "EUR", Amount: 5, PaymentProviderChargeID: "pp2", BotPlatform: "telegram", BotCode: "bot"}); err == nil {
		t.Fatal("want botcharges exists error")
	}
	// SaveCharge insert error (2nd insert in the bot path)
	if err := run("u3", func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
		return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 2}
	}, TopupUserWalletRequest{Currency: "EUR", Amount: 5, PaymentProviderChargeID: "pp3", BotPlatform: "telegram", BotCode: "bot"}); err == nil {
		t.Fatal("want SaveCharge insert error")
	}
}

func TestTopupWorker_BotChargeAlreadyProcessed(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	req := TopupUserWalletRequest{Currency: "EUR", Amount: 5, PaymentProviderChargeID: "ppX", BotPlatform: "telegram", BotCode: "bot"}
	if _, _, err := runTopup(t, db, seedParams("ua", "EUR", 0), req); err != nil {
		t.Fatalf("first bot topup: %v", err)
	}
	// A fresh user (clean LastTransaction) replaying the same bot chargeID hits the
	// durable botcharges index → ErrAlreadyProcessed.
	if _, _, err := runTopup(t, db, seedParams("ub", "EUR", 0), req); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("bot replay: want ErrAlreadyProcessed, got %v", err)
	}
}

func TestTopupUserWallet_PublicAPI(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 0)
	orig := dal4userus.RunUserWorker
	defer func() { dal4userus.RunUserWorker = orig }()
	dal4userus.RunUserWorker = func(ctx facade.ContextWithUser, mustExist bool, worker func(facade.ContextWithUser, dal.ReadwriteTransaction, *dal4userus.UserWorkerParams) error) error {
		return db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
			return worker(facade.NewContextWithUser(c, ctx.User()), tx, params)
		})
	}
	fctx := facade.NewContextWithUserID(context.Background(), "u1")
	if _, bal, err := TopupUserWallet(fctx, TopupUserWalletRequest{Currency: "EUR", Amount: 77, PaymentProviderChargeID: "pp1"}); err != nil || bal != 77 {
		t.Fatalf("TopupUserWallet: bal=%d err=%v", bal, err)
	}
	// validation error path
	if _, _, err := TopupUserWallet(fctx, TopupUserWalletRequest{Amount: 1}); err == nil {
		t.Fatal("want validation error")
	}
	// worker-error path (covers the closure error return)
	boom := errors.New("worker boom")
	dal4userus.RunUserWorker = func(ctx facade.ContextWithUser, mustExist bool, worker func(facade.ContextWithUser, dal.ReadwriteTransaction, *dal4userus.UserWorkerParams) error) error {
		return db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
			return worker(facade.NewContextWithUser(c, ctx.User()), &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 1, failInsertMulti: boom}, seedParams("u1", "EUR", 0))
		})
	}
	if _, _, err := TopupUserWallet(fctx, TopupUserWalletRequest{Currency: "EUR", Amount: 5, PaymentProviderChargeID: "pp2"}); err == nil {
		t.Fatal("want worker error")
	}
}
