package facade4wallet

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func TestTopupUserWalletRequest_Validate(t *testing.T) {
	base := TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 100, PaymentProviderChargeID: "pp1"}
	cases := []struct {
		name    string
		mutate  func(*TopupUserWalletRequest)
		wantErr bool
	}{
		{"valid", func(*TopupUserWalletRequest) {}, false},
		{"no-currency", func(r *TopupUserWalletRequest) { r.Currency = "" }, true},
		{"zero-amount", func(r *TopupUserWalletRequest) { r.Amount = 0 }, true},
		{"messenger-charge-only", func(r *TopupUserWalletRequest) {
			r.PaymentProviderChargeID = ""
			r.MessengerChargeID = "tg1"
		}, false},
		{"no-charge-id", func(r *TopupUserWalletRequest) {
			r.PaymentProviderChargeID = ""
			r.MessengerChargeID = ""
		}, true},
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

func TestTopupUserWalletRequest_ValidatePaymentMode(t *testing.T) {
	for _, tc := range []struct {
		mode    string
		wantErr bool
	}{
		{"", false},
		{PaymentModeTest, false},
		{PaymentModeLive, false},
		{"sandbox", true},
	} {
		request := TopupUserWalletRequest{
			Product:                 "sneat",
			Currency:                "EUR",
			Amount:                  100,
			PaymentProviderChargeID: "provider_charge",
			PaymentMode:             tc.mode,
		}
		if err := request.Validate(); (err != nil) != tc.wantErr {
			t.Errorf("Validate() with payment mode %q: err=%v, wantErr=%v", tc.mode, err, tc.wantErr)
		}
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

	_, bal, err := runTopup(t, db, params, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 250, PaymentProviderChargeID: "pp1"})
	if err != nil || bal != 250 {
		t.Fatalf("topup: bal=%d err=%v", bal, err)
	}
	// Replay same PaymentProviderChargeID → dedup via the authoritative topup
	// charge-id ledger (TopupChargeKeysCollection), not WalletItem.LastTransaction.
	if _, _, err = runTopup(t, db, params, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 250, PaymentProviderChargeID: "pp1"}); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("provider replay: want ErrAlreadyProcessed, got %v", err)
	}
	// Replay same MessengerChargeID → dedup, again via the ledger (a REAL first
	// credit, not a manually-seeded LastTransaction — the ledger entry only
	// exists once the charge id has actually gone through a credit).
	params2 := seedParams("u2", "EUR", 0)
	if _, bal, err = runTopup(t, db, params2, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 10, MessengerChargeID: "mc1"}); err != nil || bal != 10 {
		t.Fatalf("messenger first: bal=%d err=%v", bal, err)
	}
	if _, _, err = runTopup(t, db, params2, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 10, MessengerChargeID: "mc1"}); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("messenger replay: want ErrAlreadyProcessed, got %v", err)
	}
}

// TestTopupWorker_DedupSurvivesInterleavedActivity is the review's exact repro
// for the LastTransaction-only dedupe bug: credit chargeID X, interleave
// ANOTHER credit Y for the same user+currency (which overwrites
// WalletItem.LastTransaction so it no longer points at X), then redeliver X.
// The old code compared only against LastTransaction and would have credited X
// a second time here. The authoritative per-charge ledger must not.
func TestTopupWorker_DedupSurvivesInterleavedActivity(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 0)

	// 1) credit chargeID X.
	_, bal, err := runTopup(t, db, params, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 500, PaymentProviderChargeID: "ch_X", PaymentMode: PaymentModeLive})
	if err != nil || bal != 500 {
		t.Fatalf("first credit (X): bal=%d err=%v", bal, err)
	}

	// 2) interleave another credit Y — this OVERWRITES WalletItem.LastTransaction,
	// which is exactly what defeated the old LastTransaction-only dedupe.
	_, bal, err = runTopup(t, db, params, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 300, PaymentProviderChargeID: "ch_Y", PaymentMode: PaymentModeLive})
	if err != nil || bal != 800 {
		t.Fatalf("interleaved credit (Y): bal=%d err=%v", bal, err)
	}
	if got := params.User.Data.Wallet["sneat:EUR"].LastTransaction.ProviderPaymentChargeID; got != "ch_Y" {
		t.Fatalf("precondition: LastTransaction should now point at Y, got %q", got)
	}

	// 3) Stripe redelivers X (e.g. a retried webhook). Must be a no-op
	// (ErrAlreadyProcessed), NOT a second credit.
	if _, _, err = runTopup(t, db, params, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 500, PaymentProviderChargeID: "ch_X", PaymentMode: PaymentModeLive}); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("redelivered X: want ErrAlreadyProcessed, got %v", err)
	}
	if got := params.User.Data.Wallet["sneat:EUR"].Balance; got != 800 {
		t.Fatalf("balance after redelivered X = %d, want 800 (X must not be credited twice)", got)
	}
	if got := params.User.Data.Wallet["sneat:EUR"].CashIn; got != 800 {
		t.Fatalf("cashIn after redelivered X = %d, want 800 (X must not be credited twice)", got)
	}
}

// TestTopupWorker_PersistsPaymentMode confirms PaymentMode is persisted both on
// the wallet transaction record (the auditable history) and on the topup
// charge-id ledger record (the dedupe index), verbatim from the request.
func TestTopupWorker_PersistsPaymentMode(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 0)
	userID := params.User.ID

	txID, _, err := runTopup(t, db, params, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 100, PaymentProviderChargeID: "pp_mode", PaymentMode: PaymentModeTest})
	if err != nil {
		t.Fatalf("topup: %v", err)
	}

	// The wallet transaction record carries the mode.
	txnEntry := dal4wallet.NewTransactionEntry(userID, txID, new(dbo4wallet.WalletTransactionDbo))
	if err = db.RunReadwriteTransaction(context.Background(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Get(c, txnEntry.Record)
	}); err != nil {
		t.Fatalf("get transaction record: %v", err)
	}
	if txnEntry.Data.PaymentMode != PaymentModeTest {
		t.Fatalf("transaction PaymentMode = %q, want %q", txnEntry.Data.PaymentMode, PaymentModeTest)
	}

	// The dedupe ledger record also carries the mode (for audit).
	chargeKey := newTopupChargeKey(userID, "pp_mode")
	chargeRecord := record.NewRecordWithData(chargeKey, new(topupChargeDbo))
	if err = db.RunReadwriteTransaction(context.Background(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Get(c, chargeRecord)
	}); err != nil {
		t.Fatalf("get topup charge ledger record: %v", err)
	}
	if got := chargeRecord.Data().(*topupChargeDbo).PaymentMode; got != PaymentModeTest {
		t.Fatalf("ledger PaymentMode = %q, want %q", got, PaymentModeTest)
	}
}

func TestTopupWorker_AccumulatesCashIn(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "", 0)
	if _, _, err := runTopup(t, db, params, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 250, PaymentProviderChargeID: "pp1"}); err != nil {
		t.Fatalf("first topup: %v", err)
	}
	if _, _, err := runTopup(t, db, params, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 150, PaymentProviderChargeID: "pp2"}); err != nil {
		t.Fatalf("second topup: %v", err)
	}
	item := params.User.Data.Wallet["sneat:EUR"]
	if item.Balance != 400 || item.CashIn != 400 {
		t.Fatalf("after two topups: balance=%d cashIn=%d, want 400/400", item.Balance, item.CashIn)
	}
}

func TestTopupWorker_BotPlatform(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	// BotPlatform set without BotCode → error.
	params := seedParams("u1", "EUR", 0)
	if _, _, err := runTopup(t, db, params, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 5, PaymentProviderChargeID: "pp1", BotPlatform: "telegram"}); err == nil {
		t.Fatal("want error for BotPlatform without BotCode")
	}
	// BotPlatform + BotCode → botcharges saved; a replay is then ErrAlreadyProcessed.
	params = seedParams("u1", "EUR", 0)
	if _, bal, err := runTopup(t, db, params, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 30, PaymentProviderChargeID: "pp9", BotPlatform: "telegram", BotCode: "committedbot"}); err != nil || bal != 30 {
		t.Fatalf("bot topup: bal=%d err=%v", bal, err)
	}
	// MessengerChargeID-only (no provider charge) → chargeID falls back to it.
	params = seedParams("u5", "EUR", 0)
	if _, bal, err := runTopup(t, db, params, TopupUserWalletRequest{Product: "sneat", Currency: "XTR", Amount: 7, MessengerChargeID: "mc5", BotPlatform: "telegram", BotCode: "committedbot"}); err != nil || bal != 7 {
		t.Fatalf("messenger-only bot topup: bal=%d err=%v", bal, err)
	}
	// A different Telegram charge must get its own durable index entry rather
	// than colliding on an empty provider charge ID.
	params = seedParams("u6", "XTR", 0)
	if _, bal, err := runTopup(t, db, params, TopupUserWalletRequest{Product: "sneat", Currency: "XTR", Amount: 9, MessengerChargeID: "mc6", BotPlatform: "telegram", BotCode: "committedbot"}); err != nil || bal != 9 {
		t.Fatalf("second messenger-only bot topup: bal=%d err=%v", bal, err)
	}
}

func TestTopupWorker_PersistsTelegramAuditFields(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "XTR", 0)
	request := TopupUserWalletRequest{
		Product:           "sneat",
		Currency:          "XTR",
		Amount:            25,
		InvoicePayload:    "commitius-fund:c1:XTR:25",
		MessengerUserID:   "123456",
		MessengerChargeID: "tg_charge_1",
		BotPlatform:       "telegram",
		BotCode:           "committedbot",
		PaymentMode:       "",
	}
	transactionID, _, err := runTopup(t, db, params, request)
	if err != nil {
		t.Fatalf("topup: %v", err)
	}
	entry := dal4wallet.NewTransactionEntry("u1", transactionID, &dbo4wallet.WalletTransactionDbo{})
	if err = db.Get(context.Background(), entry.Record); err != nil {
		t.Fatalf("get wallet transaction: %v", err)
	}
	got := entry.Data
	if got.InvoicePayload != request.InvoicePayload ||
		got.MessengerUserID != request.MessengerUserID ||
		got.MessengerChargeID != request.MessengerChargeID ||
		got.AppID != request.BotCode ||
		got.PaymentMode != request.PaymentMode {
		t.Fatalf("wallet transaction audit fields = %+v", got)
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
	// transaction insert error (1st insert: the wallet transaction record)
	if err := run("u1", func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
		return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 1}
	}, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 5, PaymentProviderChargeID: "pp1"}); err == nil {
		t.Fatal("want txn insert error")
	}
	// topup charge ledger read / botcharges Exists error — the
	// authoritative ledger check runs before the botcharges check, so this now
	// fails there first; either way an error must surface.
	if err := run("u2", func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
		return &faultyTx{ReadwriteTransaction: tx, failExists: errors.New("exists boom")}
	}, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 5, PaymentProviderChargeID: "pp2", BotPlatform: "telegram", BotCode: "bot"}); err == nil {
		t.Fatal("want exists error")
	}
	// botcharges Exists error on call 1 (the ledger check now reads via Get)
	if err := run("u2b", func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
		return &faultyTx{ReadwriteTransaction: tx, failExists: errors.New("botcharge exists boom"), failExistsOnCall: 1}
	}, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 5, PaymentProviderChargeID: "pp2b", BotPlatform: "telegram", BotCode: "bot"}); err == nil {
		t.Fatal("want botcharge exists error")
	}
	// topup charge ledger insert error (2nd insert, after the wallet transaction
	// record and before botcharges.SaveCharge)
	if err := run("u3", func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
		return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 2}
	}, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 5, PaymentProviderChargeID: "pp3", BotPlatform: "telegram", BotCode: "bot"}); err == nil {
		t.Fatal("want topup charge ledger insert error")
	}
	// SaveCharge insert error (3rd insert: wallet transaction, then the topup
	// charge ledger, then botcharges.SaveCharge)
	if err := run("u4", func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
		return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 3}
	}, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 5, PaymentProviderChargeID: "pp4", BotPlatform: "telegram", BotCode: "bot"}); err == nil {
		t.Fatal("want SaveCharge insert error")
	}
}

func TestTopupWorker_BotChargeAlreadyProcessed(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	req := TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 5, PaymentProviderChargeID: "ppX", BotPlatform: "telegram", BotCode: "bot"}
	if _, _, err := runTopup(t, db, seedParams("ua", "EUR", 0), req); err != nil {
		t.Fatalf("first bot topup: %v", err)
	}
	// A fresh user (clean LastTransaction) replaying the same bot chargeID hits the
	// durable botcharges index. The charge is bound to no verifiable owner or
	// product here, so it is a conflict, never an acknowledgement, and the
	// second user is not credited.
	params := seedParams("ub", "EUR", 0)
	if _, _, err := runTopup(t, db, params, req); !errors.Is(err, ErrIdempotencyConflict) || errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("bot replay: want ErrIdempotencyConflict, got %v", err)
	}
	if got := params.User.Data.Wallet["sneat:EUR"].Balance; got != 0 {
		t.Fatalf("second user credited %d", got)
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
	if _, bal, err := TopupUserWallet(fctx, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 77, PaymentProviderChargeID: "pp1"}); err != nil || bal != 77 {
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
	if _, _, err := TopupUserWallet(fctx, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 5, PaymentProviderChargeID: "pp2"}); err == nil {
		t.Fatal("want worker error")
	}
}

func TestTopupChargeDbo_Validate(t *testing.T) {
	dbo := &topupChargeDbo{}
	if err := dbo.Validate(); err == nil {
		t.Fatal("expected error on empty currency")
	}
	dbo.Currency = "EUR"
	if err := dbo.Validate(); err == nil {
		t.Fatal("expected error on zero amount")
	}
	dbo.Amount = 100
	dbo.CreatedAt = time.Now()
	if err := dbo.Validate(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}
