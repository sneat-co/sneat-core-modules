package facade4wallet

import (
	"context"
	"errors"
	"math"
	"strings"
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
	base := TopupUserWalletRequest{Currency: "EUR", Amount: 100, PaymentProviderChargeID: "pp1"}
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

	_, bal, err := runTopup(t, db, params, TopupUserWalletRequest{Currency: "EUR", Amount: 250, PaymentProviderChargeID: "pp1"})
	if err != nil || bal != 250 {
		t.Fatalf("topup: bal=%d err=%v", bal, err)
	}
	// Replay same PaymentProviderChargeID → dedup via the authoritative topup
	// charge-id ledger (TopupChargeKeysCollection), not WalletItem.LastTransaction.
	if _, _, err = runTopup(t, db, params, TopupUserWalletRequest{Currency: "EUR", Amount: 250, PaymentProviderChargeID: "pp1"}); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("provider replay: want ErrAlreadyProcessed, got %v", err)
	}
	// Replay same MessengerChargeID → dedup, again via the ledger (a REAL first
	// credit, not a manually-seeded LastTransaction — the ledger entry only
	// exists once the charge id has actually gone through a credit).
	params2 := seedParams("u2", "EUR", 0)
	if _, bal, err = runTopup(t, db, params2, TopupUserWalletRequest{Currency: "EUR", Amount: 10, MessengerChargeID: "mc1"}); err != nil || bal != 10 {
		t.Fatalf("messenger first: bal=%d err=%v", bal, err)
	}
	if _, _, err = runTopup(t, db, params2, TopupUserWalletRequest{Currency: "EUR", Amount: 5, MessengerChargeID: "mc1"}); !errors.Is(err, ErrAlreadyProcessed) {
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
	_, bal, err := runTopup(t, db, params, TopupUserWalletRequest{Currency: "EUR", Amount: 500, PaymentProviderChargeID: "ch_X", PaymentMode: PaymentModeLive})
	if err != nil || bal != 500 {
		t.Fatalf("first credit (X): bal=%d err=%v", bal, err)
	}

	// 2) interleave another credit Y — this OVERWRITES WalletItem.LastTransaction,
	// which is exactly what defeated the old LastTransaction-only dedupe.
	_, bal, err = runTopup(t, db, params, TopupUserWalletRequest{Currency: "EUR", Amount: 300, PaymentProviderChargeID: "ch_Y", PaymentMode: PaymentModeLive})
	if err != nil || bal != 800 {
		t.Fatalf("interleaved credit (Y): bal=%d err=%v", bal, err)
	}
	if got := params.User.Data.Wallet["EUR"].LastTransaction.ProviderPaymentChargeID; got != "ch_Y" {
		t.Fatalf("precondition: LastTransaction should now point at Y, got %q", got)
	}

	// 3) Stripe redelivers X (e.g. a retried webhook). Must be a no-op
	// (ErrAlreadyProcessed), NOT a second credit.
	if _, _, err = runTopup(t, db, params, TopupUserWalletRequest{Currency: "EUR", Amount: 500, PaymentProviderChargeID: "ch_X", PaymentMode: PaymentModeLive}); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("redelivered X: want ErrAlreadyProcessed, got %v", err)
	}
	if got := params.User.Data.Wallet["EUR"].Balance; got != 800 {
		t.Fatalf("balance after redelivered X = %d, want 800 (X must not be credited twice)", got)
	}
	if got := params.User.Data.Wallet["EUR"].CashIn; got != 800 {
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

	txID, _, err := runTopup(t, db, params, TopupUserWalletRequest{Currency: "EUR", Amount: 100, PaymentProviderChargeID: "pp_mode", PaymentMode: PaymentModeTest})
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
	if _, bal, err := runTopup(t, db, params, TopupUserWalletRequest{Currency: "XTR", Amount: 7, MessengerChargeID: "mc5", BotPlatform: "telegram", BotCode: "committedbot"}); err != nil || bal != 7 {
		t.Fatalf("messenger-only bot topup: bal=%d err=%v", bal, err)
	}
	// A different Telegram charge must get its own durable index entry rather
	// than colliding on an empty provider charge ID.
	params = seedParams("u6", "XTR", 0)
	if _, bal, err := runTopup(t, db, params, TopupUserWalletRequest{Currency: "XTR", Amount: 9, MessengerChargeID: "mc6", BotPlatform: "telegram", BotCode: "committedbot"}); err != nil || bal != 9 {
		t.Fatalf("second messenger-only bot topup: bal=%d err=%v", bal, err)
	}
}

func TestTopupWorker_PersistsTelegramAuditFields(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "XTR", 0)
	request := TopupUserWalletRequest{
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
	}, TopupUserWalletRequest{Currency: "EUR", Amount: 5, PaymentProviderChargeID: "pp1"}); err == nil {
		t.Fatal("want txn insert error")
	}
	// topup charge ledger / botcharges Exists error (non-NotFound) — the
	// authoritative ledger check runs before the botcharges check, so this now
	// fails there first; either way an error must surface.
	if err := run("u2", func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
		return &faultyTx{ReadwriteTransaction: tx, failExists: errors.New("exists boom")}
	}, TopupUserWalletRequest{Currency: "EUR", Amount: 5, PaymentProviderChargeID: "pp2", BotPlatform: "telegram", BotCode: "bot"}); err == nil {
		t.Fatal("want exists error")
	}
	// botcharges Exists error on call 2 (non-NotFound)
	if err := run("u2b", func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
		return &faultyTx{ReadwriteTransaction: tx, failExists: errors.New("botcharge exists boom"), failExistsOnCall: 2}
	}, TopupUserWalletRequest{Currency: "EUR", Amount: 5, PaymentProviderChargeID: "pp2b", BotPlatform: "telegram", BotCode: "bot"}); err == nil {
		t.Fatal("want botcharge exists error")
	}
	// topup charge ledger insert error (2nd insert, after the wallet transaction
	// record and before botcharges.SaveCharge)
	if err := run("u3", func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
		return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 2}
	}, TopupUserWalletRequest{Currency: "EUR", Amount: 5, PaymentProviderChargeID: "pp3", BotPlatform: "telegram", BotCode: "bot"}); err == nil {
		t.Fatal("want topup charge ledger insert error")
	}
	// SaveCharge insert error (3rd insert: wallet transaction, then the topup
	// charge ledger, then botcharges.SaveCharge)
	if err := run("u4", func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
		return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 3}
	}, TopupUserWalletRequest{Currency: "EUR", Amount: 5, PaymentProviderChargeID: "pp4", BotPlatform: "telegram", BotCode: "bot"}); err == nil {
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

func TestTopupUserWallet_ScopedAndRecovery(t *testing.T) {
	dbo4wallet.ResetScopeRegistry()
	defer dbo4wallet.ResetScopeRegistry()

	// Unregistered scoped topup fails validation
	req := TopupUserWalletRequest{
		Currency:                "committedme:EUR",
		Amount:                  100,
		PaymentProviderChargeID: "pp_unreg",
	}
	if err := req.Validate(); !errors.Is(err, dbo4wallet.ErrScopedCurrencyNotAllowed) {
		t.Fatalf("unregistered scoped topup: want ErrScopedCurrencyNotAllowed, got %v", err)
	}

	// Register committedme
	registerCommittedMeScope(t)
	if err := req.Validate(); err != nil {
		t.Fatalf("registered scoped topup validate: %v", err)
	}

	db := sneatcoretesting.NewMemoryDB()

	// 1. Partial debt recovery: -400 + 100 -> -300
	params1 := seedParams("u1", "committedme:EUR", -400)
	item1 := params1.User.Data.Wallet["committedme:EUR"]
	item1.OverdraftLimit = 1000
	item1.Seq = 3
	params1.User.Data.Wallet["committedme:EUR"] = item1

	_, bal, err := runTopup(t, db, params1, TopupUserWalletRequest{
		Currency:                "committedme:EUR",
		Amount:                  100,
		PaymentProviderChargeID: "pp_part_rec",
	})
	if err != nil || bal != -300 {
		t.Fatalf("partial debt topup: bal=%d err=%v", bal, err)
	}
	got1 := params1.User.Data.Wallet["committedme:EUR"]
	if got1.Balance != -300 || got1.CashIn != 100 || got1.Seq != 4 {
		t.Fatalf("item after partial debt topup mismatch: %+v", got1)
	}

	// 2. Full debt recovery: -300 + 300 -> 0
	_, bal, err = runTopup(t, db, params1, TopupUserWalletRequest{
		Currency:                "committedme:EUR",
		Amount:                  300,
		PaymentProviderChargeID: "pp_full_rec",
	})
	if err != nil || bal != 0 {
		t.Fatalf("full debt topup: bal=%d err=%v", bal, err)
	}
	got2 := params1.User.Data.Wallet["committedme:EUR"]
	if got2.Balance != 0 || got2.CashIn != 400 || got2.Seq != 5 {
		t.Fatalf("item after full debt topup mismatch: %+v", got2)
	}

	// 3. Above debt recovery: start with B = -400, topup 600 -> B = 200, CashIn = 600
	params3 := seedParams("u3", "committedme:EUR", -400)
	item3 := params3.User.Data.Wallet["committedme:EUR"]
	item3.OverdraftLimit = 1000
	item3.Seq = 1
	params3.User.Data.Wallet["committedme:EUR"] = item3

	_, bal, err = runTopup(t, db, params3, TopupUserWalletRequest{
		Currency:                "committedme:EUR",
		Amount:                  600,
		PaymentProviderChargeID: "pp_above_rec",
	})
	if err != nil || bal != 200 {
		t.Fatalf("above debt topup: bal=%d err=%v", bal, err)
	}
	got3 := params3.User.Data.Wallet["committedme:EUR"]
	if got3.Balance != 200 || got3.CashIn != 600 || got3.Seq != 2 {
		t.Fatalf("item after above debt topup mismatch: %+v", got3)
	}

	// 4. Safe overflow check for negative balance with math.MaxInt
	paramsNeg := seedParams("u_neg", "EUR", -100)
	_, bal, err = runTopup(t, db, paramsNeg, TopupUserWalletRequest{
		Currency:                "EUR",
		Amount:                  math.MaxInt - 100,
		PaymentProviderChargeID: "pp_neg_max",
	})
	if err != nil || bal != math.MaxInt-200 {
		t.Fatalf("negative balance max topup: bal=%d err=%v", bal, err)
	}

	// 5. Overflow check when Balance = 10 and topup math.MaxInt fails cleanly
	paramsPos := seedParams("u_pos", "EUR", 10)
	_, _, err = runTopup(t, db, paramsPos, TopupUserWalletRequest{
		Currency:                "EUR",
		Amount:                  math.MaxInt,
		PaymentProviderChargeID: "pp_pos_max",
	})
	if err == nil || !strings.Contains(err.Error(), "overflow") {
		t.Fatalf("overflow topup: want overflow error, got %v", err)
	}
}

func TestTopupUserWallet_SequenceExhaustion(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	// Seed user with sequence right before exhaustion: math.MaxInt - 1
	params := seedParams("u_seq", "EUR", 100)
	item := params.User.Data.Wallet["EUR"]
	item.Seq = math.MaxInt - 1
	params.User.Data.Wallet["EUR"] = item

	// 1. Topup that advances sequence to math.MaxInt succeeds
	_, bal, err := runTopup(t, db, params, TopupUserWalletRequest{
		Currency:                "EUR",
		Amount:                  50,
		PaymentProviderChargeID: "pp_last_seq",
	})
	if err != nil || bal != 150 {
		t.Fatalf("topup to max seq: bal=%d err=%v", bal, err)
	}
	if params.User.Data.Wallet["EUR"].Seq != math.MaxInt {
		t.Fatalf("seq = %d, want math.MaxInt", params.User.Data.Wallet["EUR"].Seq)
	}

	// 2. Replay of pp_last_seq at exhausted sequence succeeds with ErrAlreadyProcessed (durable replay preserved!)
	_, _, err = runTopup(t, db, params, TopupUserWalletRequest{
		Currency:                "EUR",
		Amount:                  50,
		PaymentProviderChargeID: "pp_last_seq",
	})
	if !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("replay at max seq: want ErrAlreadyProcessed, got %v", err)
	}

	// 3. New topup attempt at exhausted sequence is refused with ErrWalletStale without effects
	_, _, err = runTopup(t, db, params, TopupUserWalletRequest{
		Currency:                "EUR",
		Amount:                  50,
		PaymentProviderChargeID: "pp_exhausted_new",
	})
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("new topup at max seq: want ErrWalletStale, got %v", err)
	}
	finalItem := params.User.Data.Wallet["EUR"]
	if finalItem.Balance != 150 || finalItem.Seq != math.MaxInt {
		t.Fatalf("wallet mutated on exhausted topup attempt: %+v", finalItem)
	}
}

func TestTopupUserWallet_PublicPersistenceRecoveryAndErrors(t *testing.T) {
	registerCommittedMeScope(t)
	defer dbo4wallet.ResetScopeRegistry()

	raw := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, raw, "u_topup")
	// User starts with -400 debt, 0 CashIn, seq 1
	initPersistedScopedWallet(t, raw, "u_topup", -400, 0, 1000, 1)
	fctxRaw := invoiceContext(raw, "u_topup")
	assertTransactionCount(t, fctxRaw, 0)

	// 1. First public topup: partial debt recovery (-400 + 250 -> -150)
	txID1, bal1, err := TopupUserWallet(fctxRaw, TopupUserWalletRequest{
		Currency:                "committedme:EUR",
		Amount:                  250,
		PaymentProviderChargeID: "pp_rec_1",
	})
	if err != nil {
		t.Fatalf("public topup 1 failed: %v", err)
	}
	if bal1 != -150 {
		t.Fatalf("bal1 = %d, want -150", bal1)
	}

	// Fresh committed user read
	w1 := readPersistedUserWallet(t, raw, "u_topup", "committedme:EUR")
	if w1.Balance != -150 || w1.CashIn != 250 || w1.Seq != 2 {
		t.Fatalf("committed user wallet after partial topup mismatch: %+v", w1)
	}

	// Fresh committed row read
	txnEntry1 := dal4wallet.NewTransactionEntry("u_topup", txID1, new(dbo4wallet.WalletTransactionDbo))
	if err := raw.Get(context.Background(), txnEntry1.Record); err != nil {
		t.Fatalf("get transaction row 1: %v", err)
	}
	if txnEntry1.Data.Amount != 250 || txnEntry1.Data.Balance != -150 || txnEntry1.Data.Recovered != 250 || txnEntry1.Data.Seq != 2 {
		t.Fatalf("transaction row 1 mismatch: %+v", txnEntry1.Data)
	}

	// Fresh committed charge-marker read
	chargeKey1 := newTopupChargeKey("u_topup", "pp_rec_1")
	assertRecordExists(t, raw, chargeKey1)
	assertTransactionCount(t, fctxRaw, 1)

	// 2. Second public topup: full debt recovery and transition to positive balance (-150 + 200 -> 50)
	txID2, bal2, err := TopupUserWallet(fctxRaw, TopupUserWalletRequest{
		Currency:                "committedme:EUR",
		Amount:                  200,
		PaymentProviderChargeID: "pp_rec_2",
	})
	if err != nil {
		t.Fatalf("public topup 2 failed: %v", err)
	}
	if bal2 != 50 {
		t.Fatalf("bal2 = %d, want 50", bal2)
	}

	// Fresh committed user read
	w2 := readPersistedUserWallet(t, raw, "u_topup", "committedme:EUR")
	if w2.Balance != 50 || w2.CashIn != 450 || w2.Seq != 3 {
		t.Fatalf("committed user wallet after full topup mismatch: %+v", w2)
	}

	// Fresh committed row read
	txnEntry2 := dal4wallet.NewTransactionEntry("u_topup", txID2, new(dbo4wallet.WalletTransactionDbo))
	if err := raw.Get(context.Background(), txnEntry2.Record); err != nil {
		t.Fatalf("get transaction row 2: %v", err)
	}
	if txnEntry2.Data.Amount != 200 || txnEntry2.Data.Balance != 50 || txnEntry2.Data.Recovered != 150 || txnEntry2.Data.Seq != 3 {
		t.Fatalf("transaction row 2 mismatch: %+v", txnEntry2.Data)
	}

	// Fresh committed charge-marker read
	chargeKey2 := newTopupChargeKey("u_topup", "pp_rec_2")
	assertRecordExists(t, raw, chargeKey2)
	assertTransactionCount(t, fctxRaw, 2)

	// 3. Deduplication / replay proof via public facade
	_, _, err = TopupUserWallet(fctxRaw, TopupUserWalletRequest{
		Currency:                "committedme:EUR",
		Amount:                  250,
		PaymentProviderChargeID: "pp_rec_1",
	})
	if !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("replay topup: want ErrAlreadyProcessed, got %v", err)
	}
	wReplay := readPersistedUserWallet(t, raw, "u_topup", "committedme:EUR")
	if wReplay.Balance != 50 || wReplay.Seq != 3 {
		t.Fatalf("user wallet mutated on replay: %+v", wReplay)
	}
	assertTransactionCount(t, fctxRaw, 2)

	// 4. Staged fault & commit-error rollback proof with propagated errors
	topupStages := []struct {
		name       string
		failInsert int
		failSet    int
		failUpdate int
		failCommit bool
	}{
		{name: "fail_insert_1_txn_row", failInsert: 1},
		{name: "fail_insert_2_charge_marker", failInsert: 2},
		{name: "fail_update_1_user_record", failUpdate: 1},
		{name: "fail_commit_abort", failCommit: true},
	}

	for _, tc := range topupStages {
		t.Run("Topup_"+tc.name, func(t *testing.T) {
			staged := &stagedFaultDB{
				DB:               raw,
				failOnInsertCall: tc.failInsert,
				failOnSetCall:    tc.failSet,
				failOnUpdateCall: tc.failUpdate,
				failOnCommit:     tc.failCommit,
			}
			fctxFault := invoiceContext(staged, "u_topup")

			_, _, err := TopupUserWallet(fctxFault, TopupUserWalletRequest{
				Currency:                "committedme:EUR",
				Amount:                  100,
				PaymentProviderChargeID: "pp_fault_" + tc.name,
			})
			if !errors.Is(err, errStagedFault) {
				t.Fatalf("want errStagedFault on %s, got %v", tc.name, err)
			}

			// Fresh committed reads: user wallet must be unchanged
			wFault := readPersistedUserWallet(t, raw, "u_topup", "committedme:EUR")
			if wFault.Balance != 50 || wFault.CashIn != 450 || wFault.Seq != 3 {
				t.Fatalf("user wallet mutated on %s rollback: %+v", tc.name, wFault)
			}
			chargeKeyFault := newTopupChargeKey("u_topup", "pp_fault_"+tc.name)
			assertRecordNotExists(t, raw, chargeKeyFault)
			assertNoRecordsPersisted(t, raw, staged.insertedRecords)
			assertTransactionCount(t, fctxRaw, 2)
		})
	}

	// 5. Subsequent clean public topup succeeds, advancing sequence and balance
	txID3, bal3, err := TopupUserWallet(fctxRaw, TopupUserWalletRequest{
		Currency:                "committedme:EUR",
		Amount:                  100,
		PaymentProviderChargeID: "pp_clean_after_fault",
	})
	if err != nil || bal3 != 150 {
		t.Fatalf("clean topup after faults: bal=%d err=%v", bal3, err)
	}
	w3 := readPersistedUserWallet(t, raw, "u_topup", "committedme:EUR")
	if w3.Balance != 150 || w3.CashIn != 550 || w3.Seq != 4 {
		t.Fatalf("user wallet after clean topup mismatch: %+v", w3)
	}
	chargeKey3 := newTopupChargeKey("u_topup", "pp_clean_after_fault")
	assertRecordExists(t, raw, chargeKey3)
	txnEntry3 := dal4wallet.NewTransactionEntry("u_topup", txID3, new(dbo4wallet.WalletTransactionDbo))
	if err := raw.Get(context.Background(), txnEntry3.Record); err != nil {
		t.Fatalf("get txnEntry3: %v", err)
	}
	if txnEntry3.Data.Amount != 100 || txnEntry3.Data.Balance != 150 || txnEntry3.Data.Seq != 4 {
		t.Fatalf("txnEntry3 mismatch: %+v", txnEntry3.Data)
	}
	assertTransactionCount(t, fctxRaw, 3)
}
