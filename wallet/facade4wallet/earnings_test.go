package facade4wallet

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/logus"
)

var (
	earnT0      = time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)
	earnRelease = earnT0.Add(30 * 24 * time.Hour)
)

func referralRequest(id string) RecordEarningRequest {
	return RecordEarningRequest{
		EarningID:  id,
		Kind:       dbo4wallet.EarningKindReferralCommission,
		Product:    "committedme",
		ProductRef: "attr-9/" + id,
		Currency:   dbo4wallet.EUR,
		Amount:     1000,
		BaseMinor:  10000,
		BaseKind:   dbo4wallet.EarningBaseKindAfterVAT,
		RateBP:     1000,
		EarnedAt:   earnT0,
		ReleaseAt:  earnRelease,
	}
}

func serviceRequest(id string, amount int, releaseAt time.Time) RecordEarningRequest {
	return RecordEarningRequest{
		EarningID:  id,
		Kind:       dbo4wallet.EarningKindService,
		Product:    "committedme",
		ProductRef: "session/" + id,
		Currency:   dbo4wallet.EUR,
		Amount:     amount,
		EarnedAt:   earnT0,
		ReleaseAt:  releaseAt,
	}
}

// useMemoryUserWorker routes dal4userus.RunUserWorker to db with fixed params
// and a settable clock, as the other public-API tests in this package do.
func useMemoryUserWorker(t *testing.T, db dal.DB, params *dal4userus.UserWorkerParams, wrap func(dal.ReadwriteTransaction) dal.ReadwriteTransaction) {
	t.Helper()
	orig := dal4userus.RunUserWorker
	origNow := earningsNow
	t.Cleanup(func() {
		dal4userus.RunUserWorker = orig
		earningsNow = origNow
	})
	earningsNow = func() time.Time { return params.Started }
	dal4userus.RunUserWorker = func(ctx facade.ContextWithUser, mustExist bool, worker func(facade.ContextWithUser, dal.ReadwriteTransaction, *dal4userus.UserWorkerParams) error) error {
		return db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
			if wrap != nil {
				tx = wrap(tx)
			}
			return worker(facade.NewContextWithUser(c, ctx.User()), tx, params)
		})
	}
}

func getEarning(t *testing.T, db dal.DB, userID, id string) *dbo4wallet.EarningDbo {
	t.Helper()
	entry := dal4wallet.NewEarningEntry(userID, id, new(dbo4wallet.EarningDbo))
	if err := db.RunReadonlyTransaction(context.Background(), func(ctx context.Context, tx dal.ReadTransaction) error {
		return tx.Get(ctx, entry.Record)
	}); err != nil {
		t.Fatalf("get earning %s: %v", id, err)
	}
	return entry.Data
}

func TestRecordEarning_HeldNotSpendable(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "committedme:EUR", 500)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")

	held, err := RecordEarning(fctx, referralRequest("e1"))
	if err != nil || held != 1000 {
		t.Fatalf("record: held=%d err=%v", held, err)
	}
	item := params.User.Data.Wallet["committedme:EUR"]
	if item.Balance != 500 || item.Held != 1000 || item.CashIn != 0 || item.EarnedIn != 0 {
		t.Fatalf("wallet item = %+v, want balance 500 (unchanged), held 1000", item)
	}
	got := getEarning(t, db, "u1", "e1")
	if got.Status != dbo4wallet.EarningStatusHeld || !got.RecordedAt.Equal(params.Started) || got.Amount != 1000 {
		t.Fatalf("stored earning = %+v", got)
	}
	// A held earning is not spendable: the one balance is still 500.
	if _, err = SpendFromUserWallet(fctx, WalletMoveRequest{Product: "committedme", Currency: "EUR", Amount: 600, IdempotencyKey: "fee:1", Operation: "show-fee"}); !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("spend of held money: err=%v, want ErrInsufficientFunds", err)
	}
}

func TestRecordEarning_ReplayAndConflict(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "", 0)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")

	req := referralRequest("e1")
	if _, err := RecordEarning(fctx, req); err != nil {
		t.Fatalf("first: %v", err)
	}
	params.Started = params.Started.Add(time.Hour)
	if _, err := RecordEarning(fctx, req); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("equal replay: err=%v, want ErrAlreadyProcessed", err)
	}
	changed := req
	changed.Amount, changed.BaseMinor = 2000, 20000
	if _, err := RecordEarning(fctx, changed); !errors.Is(err, ErrEarningConflict) {
		t.Fatalf("different replay: err=%v, want ErrEarningConflict", err)
	}
	changedBaseKind := req
	changedBaseKind.BaseKind = dbo4wallet.EarningBaseKindGrossPaid
	if _, err := RecordEarning(fctx, changedBaseKind); !errors.Is(err, ErrEarningConflict) {
		t.Fatalf("different baseKind replay: err=%v, want ErrEarningConflict", err)
	}
	if held := params.User.Data.Wallet["committedme:EUR"].Held; held != 1000 {
		t.Fatalf("held = %d after replays, want 1000", held)
	}
}

func TestRecordEarning_Refusals(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "", 0)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")

	for _, bad := range invalidDocumentIDs {
		req := referralRequest(bad.id)
		if _, err := RecordEarning(fctx, req); err == nil || !contains(err.Error(), "earningID") {
			t.Fatalf("bad earningID %s (%q): %v", bad.name, bad.id, err)
		}
	}
	vatInclusive := referralRequest("e2")
	vatInclusive.Amount = 1230 // 10% of the VAT-inclusive €123.00
	if _, err := RecordEarning(fctx, vatInclusive); err == nil || !contains(err.Error(), "amount") {
		t.Fatalf("VAT-inclusive commission: %v", err)
	}
	future := referralRequest("e3")
	future.EarnedAt = params.Started.Add(dbo4wallet.MaxEarningClockSkew + time.Microsecond)
	future.ReleaseAt = future.EarnedAt.Add(time.Hour)
	if _, err := RecordEarning(fctx, future); err == nil || !contains(err.Error(), "earnedAt") {
		t.Fatalf("future earnedAt: %v", err)
	}
	if params.User.Data.Wallet != nil && params.User.Data.Wallet["committedme:EUR"].Held != 0 {
		t.Fatalf("refused earnings changed the wallet: %+v", params.User.Data.Wallet)
	}
}

func TestRecordEarning_ClockSkewAndSameFactReplay(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "committedme:EUR", 0)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")

	// Inside the clock skew window: accepted, and SameFact replay returns ErrAlreadyProcessed.
	inside := referralRequest("skew-inside")
	inside.EarnedAt = params.Started.Add(2 * time.Minute)
	inside.ReleaseAt = inside.EarnedAt.Add(time.Hour)
	if held, err := RecordEarning(fctx, inside); err != nil || held != 1000 {
		t.Fatalf("inside skew window: held=%d err=%v", held, err)
	}
	if _, err := RecordEarning(fctx, inside); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("inside skew replay: err=%v, want ErrAlreadyProcessed", err)
	}

	// Exactly at the clock skew boundary: accepted, and SameFact replay returns ErrAlreadyProcessed.
	boundary := referralRequest("skew-boundary")
	boundary.EarnedAt = params.Started.Add(dbo4wallet.MaxEarningClockSkew)
	boundary.ReleaseAt = boundary.EarnedAt.Add(time.Hour)
	if held, err := RecordEarning(fctx, boundary); err != nil || held != 2000 {
		t.Fatalf("at skew boundary: held=%d err=%v", held, err)
	}
	params.Started = params.Started.Add(time.Minute)
	if _, err := RecordEarning(fctx, boundary); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("boundary skew replay: err=%v, want ErrAlreadyProcessed", err)
	}

	// Just beyond the clock skew boundary: rejected without mutating wallet.
	beyond := referralRequest("skew-beyond")
	beyond.EarnedAt = params.Started.Add(dbo4wallet.MaxEarningClockSkew + time.Microsecond)
	beyond.ReleaseAt = beyond.EarnedAt.Add(time.Hour)
	if _, err := RecordEarning(fctx, beyond); err == nil || !contains(err.Error(), "earnedAt") {
		t.Fatalf("beyond skew window: err=%v, want earnedAt error", err)
	}
	if held := params.User.Data.Wallet["committedme:EUR"].Held; held != 2000 {
		t.Fatalf("held = %d after rejected skew, want 2000", held)
	}
}

// faultyGetTx injects failures on Get / GetMulti / Set.
type faultyGetTx struct {
	dal.ReadwriteTransaction
	failGet      error
	failGetMulti error
	failSet      error
}

type corruptStatusGetTx struct {
	dal.ReadwriteTransaction
	status dbo4wallet.EarningStatus
}

func (t *corruptStatusGetTx) Get(ctx context.Context, r dalrecord.Record) error {
	if err := t.ReadwriteTransaction.Get(ctx, r); err != nil {
		return err
	}
	if e, ok := r.Data().(*dbo4wallet.EarningDbo); ok {
		e.Status = t.status
	}
	return nil
}

// corruptAmountGetTx simulates an out-of-band stored earning with a corrupt
// Amount (<= 0) on Get / GetMulti and tracks whether any write was attempted.
type corruptAmountGetTx struct {
	dal.ReadwriteTransaction
	amount     int
	writeCalls int
}

func (t *corruptAmountGetTx) Get(ctx context.Context, r dalrecord.Record) error {
	if err := t.ReadwriteTransaction.Get(ctx, r); err != nil {
		return err
	}
	if e, ok := r.Data().(*dbo4wallet.EarningDbo); ok {
		e.Amount = t.amount
	}
	return nil
}

func (t *corruptAmountGetTx) GetMulti(ctx context.Context, rs []dalrecord.Record) error {
	if err := t.ReadwriteTransaction.GetMulti(ctx, rs); err != nil {
		return err
	}
	for _, r := range rs {
		if e, ok := r.Data().(*dbo4wallet.EarningDbo); ok {
			e.Amount = t.amount
		}
	}
	return nil
}

func (t *corruptAmountGetTx) Set(ctx context.Context, r dalrecord.Record) error {
	t.writeCalls++
	return t.ReadwriteTransaction.Set(ctx, r)
}

func (t *corruptAmountGetTx) Insert(ctx context.Context, r dalrecord.Record, opts ...dal.InsertOption) error {
	t.writeCalls++
	return t.ReadwriteTransaction.Insert(ctx, r, opts...)
}

func (t *faultyGetTx) Get(ctx context.Context, r dalrecord.Record) error {
	if t.failGet != nil {
		return t.failGet
	}
	return t.ReadwriteTransaction.Get(ctx, r)
}

func (t *faultyGetTx) GetMulti(ctx context.Context, rs []dalrecord.Record) error {
	if t.failGetMulti != nil {
		return t.failGetMulti
	}
	return t.ReadwriteTransaction.GetMulti(ctx, rs)
}

func (t *faultyGetTx) Set(ctx context.Context, r dalrecord.Record) error {
	if t.failSet != nil {
		return t.failSet
	}
	return t.ReadwriteTransaction.Set(ctx, r)
}

func TestRecordEarning_IOErrors(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "", 0)
	params.Started = earnT0.Add(time.Hour)

	useMemoryUserWorker(t, db, params, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
		return &faultyGetTx{ReadwriteTransaction: tx, failGet: errors.New("get boom")}
	})
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")
	if _, err := RecordEarning(fctx, referralRequest("e1")); err == nil || !contains(err.Error(), "get boom") {
		t.Fatalf("get error: %v", err)
	}

	useMemoryUserWorker(t, db, params, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
		return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 1}
	})
	if _, err := RecordEarning(fctx, referralRequest("e1")); err == nil || !contains(err.Error(), "insert earning") {
		t.Fatalf("insert error: %v", err)
	}
}

func TestReleaseDueEarnings_ReleasesOnlyDue(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "committedme:EUR", 0)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")

	for _, req := range []RecordEarningRequest{
		serviceRequest("s1", 15000, earnRelease),
		referralRequest("r1"),
		serviceRequest("s2", 7000, earnRelease.Add(24*time.Hour)), // released a day later
	} {
		if _, err := RecordEarning(fctx, req); err != nil {
			t.Fatalf("record %s: %v", req.EarningID, err)
		}
	}

	params.Started = earnRelease.Add(-time.Second) // just before the hold ends
	if n, more, err := ReleaseDueEarnings(fctx); err != nil || n != 0 || more {
		t.Fatalf("early release: n=%d more=%v err=%v", n, more, err)
	}

	params.Started = earnRelease // inclusive: released when now >= releaseAt
	n, more, err := ReleaseDueEarnings(fctx)
	if err != nil || n != 2 || more {
		t.Fatalf("release: n=%d more=%v err=%v", n, more, err)
	}
	item := params.User.Data.Wallet["committedme:EUR"]
	if item.Balance != 16000 || item.Held != 7000 || item.EarnedIn != 16000 || item.CashIn != 0 {
		t.Fatalf("after release: %+v", item)
	}
	if got := getEarning(t, db, "u1", "s1"); got.Status != dbo4wallet.EarningStatusReleased || got.ReleasedAt == nil || !got.ReleasedAt.Equal(earnRelease) {
		t.Fatalf("s1 after release: %+v", got)
	}
	if got := getEarning(t, db, "u1", "s2"); got.Status != dbo4wallet.EarningStatusHeld {
		t.Fatalf("s2 must stay held: %+v", got)
	}
	txns, err := ListUserTransactions(fctx, 0)
	if err != nil || len(txns) != 2 {
		t.Fatalf("ledger: %d entries, err=%v; want 2 release credits", len(txns), err)
	}
	for _, txn := range txns {
		if txn.Data.Operation != EarningReleaseOperation || txn.Data.Type != dbo4wallet.TransactionTypeCredit {
			t.Fatalf("ledger entry = %+v", txn.Data)
		}
	}

	// Replay at the same instant releases nothing more.
	if n, more, err = ReleaseDueEarnings(fctx); err != nil || n != 0 || more {
		t.Fatalf("replay: n=%d more=%v err=%v", n, more, err)
	}

	// The one balance pays a show fee and a payout from released earnings.
	if _, err = SpendFromUserWallet(fctx, WalletMoveRequest{Product: "committedme", Currency: "EUR", Amount: 2000, IdempotencyKey: "fee:1", Operation: "show-fee"}); err != nil {
		t.Fatalf("show fee from released earnings: %v", err)
	}
	if _, err = WithdrawFromUserWallet(fctx, WalletMoveRequest{Product: "committedme", Currency: "EUR", Amount: 14000, IdempotencyKey: "payout:1", Operation: "payout"}); err != nil {
		t.Fatalf("payout of released earnings (top-ups + released): %v", err)
	}
	if _, err = WithdrawFromUserWallet(fctx, WalletMoveRequest{Product: "committedme", Currency: "EUR", Amount: 1, IdempotencyKey: "payout:2", Operation: "payout"}); !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("over-withdraw: err=%v", err)
	}
}

func TestWithdraw_CeilingIsTopUpsPlusReleased(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "committedme:EUR", 3000)
	item := params.User.Data.Wallet["committedme:EUR"]
	item.CashIn, item.EarnedIn = 1000, 1000 // €10 topped up, €10 released, €10 promotional credit
	params.User.Data.Wallet["committedme:EUR"] = item
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")

	if _, err := WithdrawFromUserWallet(fctx, WalletMoveRequest{Product: "committedme", Currency: "EUR", Amount: 2001, IdempotencyKey: "w1", Operation: "payout"}); !errors.Is(err, ErrWithdrawalExceedsPaidIn) {
		t.Fatalf("credit must stay non-withdrawable: err=%v", err)
	}
	if _, err := WithdrawFromUserWallet(fctx, WalletMoveRequest{Product: "committedme", Currency: "EUR", Amount: 2000, IdempotencyKey: "w2", Operation: "payout"}); err != nil {
		t.Fatalf("top-ups + released: %v", err)
	}
}

func TestReleaseDueEarnings_Errors(t *testing.T) {
	if _, _, err := ReleaseDueEarnings(facade.NewContextWithUserID(withDB(nil, errors.New("no db")), "u1")); err == nil {
		t.Fatal("want db error")
	}
	qctx := facade.NewContextWithUserID(withDB(faultyQueryDB{DB: sneatcoretesting.NewMemoryDB(), err: errors.New("query boom")}, nil), "u1")
	if _, _, err := ReleaseDueEarnings(qctx); err == nil || !contains(err.Error(), "query boom") {
		t.Fatalf("want query error, got %v", err)
	}

	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "committedme:EUR", 0)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")
	if n, more, err := ReleaseDueEarnings(fctx); err != nil || n != 0 || more {
		t.Fatalf("no earnings: n=%d more=%v err=%v", n, more, err)
	}
	if _, err := RecordEarning(fctx, referralRequest("r1")); err != nil {
		t.Fatal(err)
	}
	params.Started = earnRelease

	for _, c := range []struct {
		name string
		wrap func(dal.ReadwriteTransaction) dal.ReadwriteTransaction
	}{
		{"get multi boom", func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyGetTx{ReadwriteTransaction: tx, failGetMulti: errors.New("get multi boom")}
		}},
		{"set boom", func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyGetTx{ReadwriteTransaction: tx, failSet: errors.New("set boom")}
		}},
		{"injected insert failure", func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 1}
		}},
	} {
		name := c.name
		// The real worker reloads the user per transaction; these fixed params do
		// not roll back, so restore the held amount before each attempt.
		params.User.Data.Wallet["committedme:EUR"] = dbo4wallet.WalletItem{Held: 1000}
		useMemoryUserWorker(t, db, params, c.wrap)
		if _, more, err := ReleaseDueEarnings(fctx); err == nil || more || !contains(err.Error(), name) {
			t.Fatalf("%s: more=%v got %v", name, more, err)
		}
	}
}

func TestReleaseEarningsTxWorker_Edges(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "committedme:EUR", 0)
	params.Started = earnRelease
	run := func(ids []string) (n int, err error) {
		_ = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			n, err = releaseEarningsTxWorker(facade.NewContextWithUserID(ctx, "u1"), tx, params, ids)
			return err
		})
		return
	}
	// A missing earning (never recorded) is skipped.
	if n, err := run([]string{"missing"}); err != nil || n != 0 {
		t.Fatalf("missing: n=%d err=%v", n, err)
	}
	// A held earning whose wallet Held is lower than its amount means the ledger
	// is inconsistent: fail closed, move nothing.
	dbo := &dbo4wallet.EarningDbo{
		Kind: dbo4wallet.EarningKindService, Product: "committedme", ProductRef: "s/x", Currency: "EUR",
		Amount: 500, EarnedAt: earnT0, ReleaseAt: earnRelease, RecordedAt: earnT0, Status: dbo4wallet.EarningStatusHeld,
	}
	entry := dal4wallet.NewEarningEntry("u1", "x", dbo)
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, entry.Record)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := run([]string{"x"}); !errors.Is(err, ErrHeldBelowEarning) {
		t.Fatalf("inconsistent held: err=%v, want ErrHeldBelowEarning", err)
	}
	// A nil wallet map is created on demand (then fails closed the same way).
	params.User.Data.Wallet = nil
	if _, err := run([]string{"x"}); !errors.Is(err, ErrHeldBelowEarning) {
		t.Fatalf("nil wallet: err=%v", err)
	}
	if params.User.Data.Wallet == nil {
		t.Fatal("expected nil wallet map to be initialized")
	}
	// Stored held earnings with Amount <= 0 fail closed without writing anything.
	for _, amount := range []int{0, -100} {
		for _, nilWallet := range []bool{true, false} {
			if nilWallet {
				params.User.Data.Wallet = nil
			} else {
				params.User.Data.Wallet = map[string]dbo4wallet.WalletItem{"committedme:EUR": {Held: 500}}
			}
			var wrapped *corruptAmountGetTx
			var n int
			var err error
			_ = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				wrapped = &corruptAmountGetTx{ReadwriteTransaction: tx, amount: amount}
				n, err = releaseEarningsTxWorker(facade.NewContextWithUserID(ctx, "u1"), wrapped, params, []string{"x"})
				return err
			})
			if err == nil || n != 0 || !contains(err.Error(), "non-positive amount") {
				t.Fatalf("release amount=%d (nilWallet=%v): n=%d err=%v, want non-positive amount error", amount, nilWallet, n, err)
			}
			if wrapped.writeCalls != 0 {
				t.Fatalf("release amount=%d (nilWallet=%v) attempted %d writes", amount, nilWallet, wrapped.writeCalls)
			}
			if !nilWallet {
				if got := params.User.Data.Wallet["committedme:EUR"]; got.Held != 500 || got.Balance != 0 || got.EarnedIn != 0 {
					t.Fatalf("release amount=%d mutated wallet: %+v", amount, got)
				}
			}
			if got := getEarning(t, db, "u1", "x"); got.Status != dbo4wallet.EarningStatusHeld || got.ReleasedAt != nil {
				t.Fatalf("release amount=%d mutated earning: %+v", amount, got)
			}
		}
	}
	txns, err := ListUserTransactions(facade.NewContextWithUserID(withDB(db, nil), "u1"), 0)
	if err != nil || len(txns) != 0 {
		t.Fatalf("release non-positive amount wrote ledger: %d txns err=%v", len(txns), err)
	}
	// Release before ReleaseAt inside the tx (e.g. stale candidate list) is skipped.
	params.Started = earnRelease.Add(-time.Second)
	params.User.Data.Wallet = map[string]dbo4wallet.WalletItem{"committedme:EUR": {Held: 500}}
	if n, err := run([]string{"x"}); err != nil || n != 0 {
		t.Fatalf("future earning in tx: n=%d err=%v", n, err)
	}
	// Overflow guards on Balance += and EarnedIn += fail closed.
	params.Started = earnRelease
	params.User.Data.Wallet = map[string]dbo4wallet.WalletItem{"committedme:EUR": {Held: 500, Balance: math.MaxInt - 499}}
	if _, err := run([]string{"x"}); err == nil || !contains(err.Error(), "balance") {
		t.Fatalf("balance overflow: err=%v", err)
	}
	params.User.Data.Wallet = map[string]dbo4wallet.WalletItem{"committedme:EUR": {Held: 500, EarnedIn: math.MaxInt - 499}}
	if _, err := run([]string{"x"}); err == nil || !contains(err.Error(), "earnedIn") {
		t.Fatalf("earnedIn overflow: err=%v", err)
	}
}

func TestRecordEarning_NanosecondTimestampReplayAndOverflow(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "committedme:EUR", 0)
	cet := time.FixedZone("CET", 3600)
	params.Started = earnT0.Add(time.Hour + 777*time.Nanosecond).In(cet)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")

	req := referralRequest("ns1")
	req.EarnedAt = earnT0.Add(123456789 * time.Nanosecond).In(cet)
	req.ReleaseAt = earnRelease.Add(987654321 * time.Nanosecond).In(cet)
	if _, err := RecordEarning(fctx, req); err != nil {
		t.Fatalf("first record: %v", err)
	}
	stored := getEarning(t, db, "u1", "ns1")
	if stored.EarnedAt.Location() != time.UTC || stored.EarnedAt.Nanosecond() != 123456000 {
		t.Fatalf("EarnedAt not canonicalized: %v (%v)", stored.EarnedAt, stored.EarnedAt.Location())
	}
	if stored.ReleaseAt.Location() != time.UTC || stored.ReleaseAt.Nanosecond() != 987654000 {
		t.Fatalf("ReleaseAt not canonicalized: %v (%v)", stored.ReleaseAt, stored.ReleaseAt.Location())
	}
	if stored.RecordedAt.Location() != time.UTC || stored.RecordedAt.Nanosecond() != 0 {
		t.Fatalf("RecordedAt not canonicalized: %v (%v)", stored.RecordedAt, stored.RecordedAt.Location())
	}
	// Replay with original nanosecond timestamps must return ErrAlreadyProcessed, not ErrEarningConflict.
	if _, err := RecordEarning(fctx, req); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("nanosecond replay: err=%v, want ErrAlreadyProcessed", err)
	}

	// Held += overflow guard fails closed without recording the earning.
	params.User.Data.Wallet["committedme:EUR"] = dbo4wallet.WalletItem{Held: math.MaxInt - 999}
	if _, err := RecordEarning(fctx, referralRequest("overflow1")); err == nil || !contains(err.Error(), "held") {
		t.Fatalf("held overflow: err=%v", err)
	}
	if params.User.Data.Wallet["committedme:EUR"].Held != math.MaxInt-999 {
		t.Fatalf("held mutated on overflow: %d", params.User.Data.Wallet["committedme:EUR"].Held)
	}
}

// capturingQueryDB wraps a dal.DB to record every executed query.
type capturingQueryDB struct {
	dal.DB
	queries []dal.Query
}

func (d *capturingQueryDB) ExecuteQueryToRecordsReader(ctx context.Context, query dal.Query) (dal.RecordsReader, error) {
	d.queries = append(d.queries, query)
	return d.DB.ExecuteQueryToRecordsReader(ctx, query)
}

func collectAndComparisons(c dal.Condition) []dal.Comparison {
	switch v := c.(type) {
	case dal.Comparison:
		return []dal.Comparison{v}
	case dal.GroupCondition:
		if v.Operator() != dal.And {
			return nil
		}
		var out []dal.Comparison
		for _, child := range v.Conditions() {
			out = append(out, collectAndComparisons(child)...)
		}
		return out
	default:
		return nil
	}
}

func assertDueHeldQuery(t *testing.T, q dal.Query, wantLimit int, wantAsOf time.Time) {
	t.Helper()
	if got := q.Limit(); got != wantLimit {
		t.Fatalf("query Limit() = %d, want %d", got, wantLimit)
	}
	sq, ok := q.(dal.StructuredQuery)
	if !ok {
		t.Fatalf("query is %T, want dal.StructuredQuery", q)
	}
	var hasStatusHeld, hasReleaseAtLE bool
	for _, cmp := range collectAndComparisons(sq.Where()) {
		field, ok := cmp.Left.(dal.FieldRef)
		if !ok {
			continue
		}
		val, ok := cmp.Right.(dal.Constant)
		if !ok {
			continue
		}
		if field.Name() == "status" && cmp.Operator == dal.Equal && val.Value == string(dbo4wallet.EarningStatusHeld) {
			hasStatusHeld = true
		}
		if field.Name() == "releaseAt" && cmp.Operator == dal.LessOrEqual {
			if ts, ok := val.Value.(time.Time); ok && ts.Equal(wantAsOf) {
				hasReleaseAtLE = true
			}
		}
	}
	if !hasStatusHeld {
		t.Fatalf("query missing status == %q predicate: %s", dbo4wallet.EarningStatusHeld, q.String())
	}
	if !hasReleaseAtLE {
		t.Fatalf("query missing releaseAt <= %v predicate: %s", wantAsOf, q.String())
	}
	orderBy := sq.OrderBy()
	if len(orderBy) != 1 {
		t.Fatalf("query OrderBy() = %v, want single releaseAt ascending", orderBy)
	}
	orderField, ok := orderBy[0].Expression().(dal.FieldRef)
	if !ok || orderField.Name() != "releaseAt" || orderBy[0].Descending() {
		t.Fatalf("query OrderBy()[0] = %v (desc=%v), want releaseAt ascending", orderBy[0], orderBy[0].Descending())
	}
}

func TestReleaseDueEarnings_Batching(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	qdb := &capturingQueryDB{DB: db}
	params := seedParams("u1", "committedme:EUR", 0)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, qdb, params, nil)
	fctx := facade.NewContextWithUserID(withDB(qdb, nil), "u1")

	const totalDue = ReleaseDueEarningsBatchLimit + 5
	// Insert due earnings in reverse releaseAt order to verify ordering by releaseAt ascending.
	for i := totalDue - 1; i >= 0; i-- {
		id := fmt.Sprintf("e-%03d", i)
		rel := earnRelease.Add(time.Duration(i) * time.Second)
		if _, err := RecordEarning(fctx, serviceRequest(id, 10, rel)); err != nil {
			t.Fatalf("record %s: %v", id, err)
		}
	}
	// Plus one future earning that must not be released.
	futureRelease := earnRelease.Add(time.Hour)
	if _, err := RecordEarning(fctx, serviceRequest("future", 99, futureRelease)); err != nil {
		t.Fatalf("record future: %v", err)
	}

	params.Started = earnRelease.Add(time.Duration(totalDue) * time.Second)
	n1, more1, err := ReleaseDueEarnings(fctx)
	if err != nil || n1 != ReleaseDueEarningsBatchLimit || !more1 {
		t.Fatalf("batch 1: n=%d more=%v err=%v, want %d true nil", n1, more1, err, ReleaseDueEarningsBatchLimit)
	}
	// Oldest 100 must be released; newest 5 must still be held.
	if got := getEarning(t, db, "u1", "e-000"); got.Status != dbo4wallet.EarningStatusReleased {
		t.Fatalf("e-000 must be released in batch 1: %+v", got)
	}
	if got := getEarning(t, db, "u1", fmt.Sprintf("e-%03d", ReleaseDueEarningsBatchLimit)); got.Status != dbo4wallet.EarningStatusHeld {
		t.Fatalf("e-%03d must wait for batch 2: %+v", ReleaseDueEarningsBatchLimit, got)
	}

	n2, more2, err := ReleaseDueEarnings(fctx)
	if err != nil || n2 != 5 || more2 {
		t.Fatalf("batch 2: n=%d more=%v err=%v, want 5 false nil", n2, more2, err)
	}
	n3, more3, err := ReleaseDueEarnings(fctx)
	if err != nil || n3 != 0 || more3 {
		t.Fatalf("batch 3: n=%d more=%v err=%v, want 0 false nil", n3, more3, err)
	}
	if len(qdb.queries) != 3 {
		t.Fatalf("captured %d queries, want 3", len(qdb.queries))
	}
	wantAsOf := dbo4wallet.CanonicalTime(params.Started)
	for _, q := range qdb.queries {
		assertDueHeldQuery(t, q, ReleaseDueEarningsBatchLimit+1, wantAsOf)
	}
	item := params.User.Data.Wallet["committedme:EUR"]
	if item.Balance != totalDue*10 || item.EarnedIn != totalDue*10 || item.Held != 99 {
		t.Fatalf("wallet after batches = %+v", item)
	}
	if got := getEarning(t, db, "u1", "future"); got.Status != dbo4wallet.EarningStatusHeld {
		t.Fatalf("future earning must remain held: %+v", got)
	}
}

// walletFaultDB wraps a real memory DB to inject faults on Insert, Set, Update
// (user wallet write), or commit while running the real dal4userus.RunUserWorker.
type walletFaultDB struct {
	dal.DB
	fault string
}

type walletFaultTx struct {
	dal.ReadwriteTransaction
	fault string
}

var errWalletFault = errors.New("injected wallet persistence failure")

func (db walletFaultDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		err := worker(ctx, walletFaultTx{tx, db.fault})
		if err == nil && db.fault == "commit" {
			return errWalletFault
		}
		return err
	}, opts...)
}

func (tx walletFaultTx) Insert(ctx context.Context, r dalrecord.Record, opts ...dal.InsertOption) error {
	if tx.fault == "insert" {
		return errWalletFault
	}
	return tx.ReadwriteTransaction.Insert(ctx, r, opts...)
}

func (tx walletFaultTx) Set(ctx context.Context, r dalrecord.Record) error {
	if tx.fault == "set" {
		return errWalletFault
	}
	return tx.ReadwriteTransaction.Set(ctx, r)
}

func (tx walletFaultTx) Update(ctx context.Context, key *dalrecord.Key, u []update.Update, opts ...dal.Precondition) error {
	if tx.fault == "wallet" {
		return errWalletFault
	}
	return tx.ReadwriteTransaction.Update(ctx, key, u, opts...)
}

func readCommittedWallet(t *testing.T, db dal.DB, userID, currency string) dbo4wallet.WalletItem {
	t.Helper()
	u := dbo4userus.NewUserEntry(userID)
	if err := db.Get(t.Context(), u.Record); err != nil {
		t.Fatalf("read committed user %s: %v", userID, err)
	}
	if !strings.Contains(currency, ":") {
		currency = "sneat:" + currency
	}
	return u.Data.Wallet[currency]
}

// TestEarnings_RealPersistence exercises RecordEarning, ReleaseDueEarnings and
// WithdrawFromUserWallet through the real dal4userus.RunUserWorker against the
// in-memory DB, reloading the committed user record after injected failures,
// successes and replays.
func TestEarnings_RealPersistence(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	const userID = "earnings-real-u1"
	seedInvoiceUser(t, db, userID)
	ctx := invoiceContext(db, userID)

	now := time.Now().UTC()
	req := RecordEarningRequest{
		EarningID:  "real-e1",
		Kind:       dbo4wallet.EarningKindReferralCommission,
		Product:    "committedme",
		ProductRef: "attr/real-e1",
		Currency:   dbo4wallet.EUR,
		Amount:     1000,
		BaseMinor:  10000,
		BaseKind:   dbo4wallet.EarningBaseKindAfterVAT,
		RateBP:     1000,
		EarnedAt:   now.Add(-2*time.Hour + 345*time.Nanosecond),
		ReleaseAt:  now.Add(-time.Hour + 678*time.Nanosecond),
	}

	// 1. RecordEarning: injected failures commit nothing.
	for _, fault := range []string{"insert", "wallet", "commit"} {
		if _, err := RecordEarning(invoiceContext(walletFaultDB{db, fault}, userID), req); !errors.Is(err, errWalletFault) {
			t.Fatalf("record fault %s: err=%v", fault, err)
		}
		if got := readCommittedWallet(t, db, userID, "committedme:EUR"); !reflect.DeepEqual(got, dbo4wallet.WalletItem{}) {
			t.Fatalf("record fault %s committed wallet: %+v", fault, got)
		}
	}
	// Success persists Held on the user record.
	if held, err := RecordEarning(ctx, req); err != nil || held != 1000 {
		t.Fatalf("record success: held=%d err=%v", held, err)
	}
	wantHeld := dbo4wallet.WalletItem{Held: 1000}
	if got := readCommittedWallet(t, db, userID, "committedme:EUR"); !reflect.DeepEqual(got, wantHeld) {
		t.Fatalf("after record: wallet=%+v want=%+v", got, wantHeld)
	}
	// Replay (with nanoseconds) returns ErrAlreadyProcessed and leaves user unchanged.
	if _, err := RecordEarning(ctx, req); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("record replay: err=%v, want ErrAlreadyProcessed", err)
	}
	if got := readCommittedWallet(t, db, userID, "committedme:EUR"); !reflect.DeepEqual(got, wantHeld) {
		t.Fatalf("after record replay: wallet=%+v want=%+v", got, wantHeld)
	}

	// 2. ReleaseDueEarnings: injected failures commit nothing.
	for _, fault := range []string{"set", "insert", "wallet", "commit"} {
		if n, more, err := ReleaseDueEarnings(invoiceContext(walletFaultDB{db, fault}, userID)); !errors.Is(err, errWalletFault) || n != 0 || more {
			t.Fatalf("release fault %s: n=%d more=%v err=%v", fault, n, more, err)
		}
		if got := readCommittedWallet(t, db, userID, "committedme:EUR"); !reflect.DeepEqual(got, wantHeld) {
			t.Fatalf("release fault %s committed wallet: %+v", fault, got)
		}
		if e := getEarning(t, db, userID, "real-e1"); e.Status != dbo4wallet.EarningStatusHeld {
			t.Fatalf("release fault %s mutated earning: %+v", fault, e)
		}
	}
	// Success moves Held -> Balance & EarnedIn on the committed user record.
	if n, more, err := ReleaseDueEarnings(ctx); err != nil || n != 1 || more {
		t.Fatalf("release success: n=%d more=%v err=%v", n, more, err)
	}
	wantReleased := dbo4wallet.WalletItem{Balance: 1000, EarnedIn: 1000}
	if got := readCommittedWallet(t, db, userID, "committedme:EUR"); !reflect.DeepEqual(got, wantReleased) {
		t.Fatalf("after release: wallet=%+v want=%+v", got, wantReleased)
	}
	// Replay releases nothing and leaves user unchanged.
	if n, more, err := ReleaseDueEarnings(ctx); err != nil || n != 0 || more {
		t.Fatalf("release replay: n=%d more=%v err=%v", n, more, err)
	}
	if got := readCommittedWallet(t, db, userID, "committedme:EUR"); !reflect.DeepEqual(got, wantReleased) {
		t.Fatalf("after release replay: wallet=%+v want=%+v", got, wantReleased)
	}

	// 3. WithdrawFromUserWallet after release: injected failures commit nothing.
	wdReq := WalletMoveRequest{Product: "committedme", Currency: dbo4wallet.EUR, Amount: 600, IdempotencyKey: "wd-real-1", Operation: "payout"}
	for _, fault := range []string{"insert", "wallet", "commit"} {
		if _, err := WithdrawFromUserWallet(invoiceContext(walletFaultDB{db, fault}, userID), wdReq); !errors.Is(err, errWalletFault) {
			t.Fatalf("withdraw fault %s: err=%v", fault, err)
		}
		if got := readCommittedWallet(t, db, userID, "committedme:EUR"); !reflect.DeepEqual(got, wantReleased) {
			t.Fatalf("withdraw fault %s committed wallet: %+v", fault, got)
		}
	}
	// Success debits Balance and increments CashOut against EarnedIn headroom.
	if bal, err := WithdrawFromUserWallet(ctx, wdReq); err != nil || bal != 400 {
		t.Fatalf("withdraw success: bal=%d err=%v", bal, err)
	}
	wantWithdrawn := dbo4wallet.WalletItem{Balance: 400, CashOut: 600, EarnedIn: 1000}
	if got := readCommittedWallet(t, db, userID, "committedme:EUR"); !reflect.DeepEqual(got, wantWithdrawn) {
		t.Fatalf("after withdraw: wallet=%+v want=%+v", got, wantWithdrawn)
	}
	// Replay returns ErrAlreadyProcessed and leaves user unchanged.
	if _, err := WithdrawFromUserWallet(ctx, wdReq); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("withdraw replay: err=%v, want ErrAlreadyProcessed", err)
	}
	if got := readCommittedWallet(t, db, userID, "committedme:EUR"); !reflect.DeepEqual(got, wantWithdrawn) {
		t.Fatalf("after withdraw replay: wallet=%+v want=%+v", got, wantWithdrawn)
	}
}

type capturedLogEntry struct {
	severity logus.Severity
	message  string
}

// strongo/logus exposes AddLogEntryHandler with no remove API, so install one
// package-level capture handler once and have each test enable and reset its
// buffer in captureWalletLogs / t.Cleanup.
var (
	walletLogMu      sync.Mutex
	walletLogActive  bool
	walletLogEntries []capturedLogEntry
	walletLogOnce    sync.Once
)

type walletLogCaptureHandler struct{}

func (walletLogCaptureHandler) Log(_ context.Context, e logus.LogEntry) error {
	walletLogMu.Lock()
	defer walletLogMu.Unlock()
	if !walletLogActive {
		return nil
	}
	walletLogEntries = append(walletLogEntries, capturedLogEntry{
		severity: e.Severity,
		message:  fmt.Sprintf(e.MessageFormat, e.MessageArgs...),
	})
	return nil
}

func captureWalletLogs(t *testing.T) func() []capturedLogEntry {
	t.Helper()
	walletLogOnce.Do(func() { logus.AddLogEntryHandler(walletLogCaptureHandler{}) })
	walletLogMu.Lock()
	walletLogEntries = nil
	walletLogActive = true
	walletLogMu.Unlock()
	t.Cleanup(func() {
		walletLogMu.Lock()
		walletLogActive = false
		walletLogEntries = nil
		walletLogMu.Unlock()
	})
	return func() []capturedLogEntry {
		walletLogMu.Lock()
		defer walletLogMu.Unlock()
		return append([]capturedLogEntry(nil), walletLogEntries...)
	}
}

func TestReleaseDueEarnings_LogsErrorOnHeldBelowEarning(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	const userID = "u-held-mismatch"
	const earningID = "earn-mismatch-42"
	params := seedParams(userID, "committedme:EUR", 0)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), userID)

	if _, err := RecordEarning(fctx, serviceRequest(earningID, 500, earnRelease)); err != nil {
		t.Fatal(err)
	}
	// Simulate an inconsistent wallet where Held dropped below the held earning's amount.
	params.User.Data.Wallet["committedme:EUR"] = dbo4wallet.WalletItem{Held: 100}
	params.Started = earnRelease

	readLogs := captureWalletLogs(t)
	n, more, err := ReleaseDueEarnings(fctx)
	if !errors.Is(err, ErrHeldBelowEarning) || n != 0 || more {
		t.Fatalf("release: n=%d more=%v err=%v, want 0 false ErrHeldBelowEarning", n, more, err)
	}
	// Fail-closed: wallet and earning remain untouched.
	if got := params.User.Data.Wallet["committedme:EUR"]; got.Held != 100 || got.Balance != 0 || got.EarnedIn != 0 {
		t.Fatalf("wallet mutated on ErrHeldBelowEarning: %+v", got)
	}
	if got := getEarning(t, db, userID, earningID); got.Status != dbo4wallet.EarningStatusHeld {
		t.Fatalf("earning mutated on ErrHeldBelowEarning: %+v", got)
	}
	entries := readLogs()
	var matched bool
	for _, e := range entries {
		if e.severity == logus.SeverityError && contains(e.message, userID) && contains(e.message, earningID) {
			matched = true
			break
		}
	}
	if !matched {
		t.Fatalf("expected error log containing userID=%q and earningID=%q, got %+v", userID, earningID, entries)
	}
}

func TestRecordEarningTx_DirectAndReplay(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	const userID = "u-record-tx"
	seedInvoiceUser(t, db, userID)
	fctx := invoiceContext(db, userID)

	now := time.Now().UTC()
	req := RecordEarningRequest{
		EarningID:  "tx-ref-1",
		Kind:       dbo4wallet.EarningKindReferralCommission,
		Product:    "committedme",
		ProductRef: "show/tx-ref-1",
		Currency:   dbo4wallet.EUR,
		Amount:     1475,
		BaseMinor:  5900,
		BaseKind:   dbo4wallet.EarningBaseKindGrossPaid,
		RateBP:     2500,
		EarnedAt:   now.Add(-2 * time.Hour),
		ReleaseAt:  now.Add(24 * time.Hour),
	}

	runRecordTx := func(r RecordEarningRequest) (int, error) {
		var held int
		err := facade.RunReadwriteTransaction(fctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			ctxWithUser := facade.NewContextWithUser(ctx, fctx.User())
			return dal4userus.RunUserWorkerTx(ctxWithUser, tx, fctx.User(), true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
				var txErr error
				held, txErr = RecordEarningTx(ctx, tx, params, r)
				return txErr
			})
		})
		return held, err
	}

	// Direct RecordEarningTx validates earningID too.
	badID := req
	badID.EarningID = "bad/id"
	if _, err := runRecordTx(badID); err == nil || !contains(err.Error(), "earningID") {
		t.Fatalf("bad earningID directly in RecordEarningTx: got %v", err)
	}

	// First record succeeds and commits.
	if held, err := runRecordTx(req); err != nil || held != 1475 {
		t.Fatalf("first RecordEarningTx: held=%d err=%v", held, err)
	}
	if got := readCommittedWallet(t, db, userID, "committedme:EUR"); got.Held != 1475 || got.Balance != 0 || got.EarnedIn != 0 {
		t.Fatalf("wallet after RecordEarningTx: %+v", got)
	}
	stored := getEarning(t, db, userID, req.EarningID)
	if stored.BaseMinor != 5900 || stored.BaseKind != dbo4wallet.EarningBaseKindGrossPaid || stored.RateBP != 2500 {
		t.Fatalf("stored earning base fields = %+v", stored)
	}

	// Equal replay returns ErrAlreadyProcessed and leaves wallet untouched.
	if _, err := runRecordTx(req); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("equal replay RecordEarningTx: err=%v, want ErrAlreadyProcessed", err)
	}
	if got := readCommittedWallet(t, db, userID, "committedme:EUR"); got.Held != 1475 {
		t.Fatalf("wallet mutated on replay: %+v", got)
	}

	// Conflict on BaseKind returns ErrEarningConflict.
	conflict := req
	conflict.BaseKind = dbo4wallet.EarningBaseKindCreatorEarnings
	if _, err := runRecordTx(conflict); !errors.Is(err, ErrEarningConflict) {
		t.Fatalf("conflict replay RecordEarningTx: err=%v, want ErrEarningConflict", err)
	}
}

func TestCancelEarning_SwitchOffPastReleaseAt(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "committedme:EUR", 500)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")

	if _, err := RecordEarning(fctx, serviceRequest("s1", 1000, earnRelease)); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordEarning(fctx, serviceRequest("s2", 400, earnRelease.Add(24*time.Hour))); err != nil {
		t.Fatal(err)
	}

	// Advance past releaseAt with global release switch OFF: still cancellable, never releases.
	cancelTime := earnRelease.Add(5 * 24 * time.Hour)
	params.Started = cancelTime
	res, err := CancelEarning(fctx, CancelEarningRequest{
		EarningID:      "s1",
		Reason:         "full payment refund",
		ReleaseEnabled: false,
	})
	if err != nil {
		t.Fatalf("cancel switch-off past releaseAt: %v", err)
	}
	if res.Released || res.Held != 400 {
		t.Fatalf("cancel result = %+v, want {Held:400 Released:false}", res)
	}
	item := params.User.Data.Wallet["committedme:EUR"]
	if item.Held != 400 || item.Balance != 500 || item.EarnedIn != 0 {
		t.Fatalf("wallet after cancel = %+v, want Held=400 Balance=500 EarnedIn=0", item)
	}
	got := getEarning(t, db, "u1", "s1")
	if got.Status != dbo4wallet.EarningStatusCancelled || got.ReleasedAt != nil || got.CancelledAt == nil || !got.CancelledAt.Equal(cancelTime) || got.CancelReason != "full payment refund" {
		t.Fatalf("cancelled earning = %+v", got)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("cancelled earning must validate: %v", err)
	}
	// Mirrors RecordEarning: no wallet transaction is written for a held cancel.
	txns, err := ListUserTransactions(fctx, 0)
	if err != nil || len(txns) != 0 {
		t.Fatalf("ledger after cancel: %d txns err=%v, want 0", len(txns), err)
	}

	// Equal replay of RecordEarning after cancel is still ErrAlreadyProcessed.
	if _, err := RecordEarning(fctx, serviceRequest("s1", 1000, earnRelease)); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("record replay after cancel: err=%v, want ErrAlreadyProcessed", err)
	}

	// ReleaseDueEarnings must never release a cancelled earning (only s2 is released once due).
	n, more, err := ReleaseDueEarnings(fctx)
	if err != nil || n != 1 || more {
		t.Fatalf("ReleaseDueEarnings after cancel: n=%d more=%v err=%v, want 1 false nil", n, more, err)
	}
	if got = getEarning(t, db, "u1", "s1"); got.Status != dbo4wallet.EarningStatusCancelled {
		t.Fatalf("s1 status changed by ReleaseDueEarnings: %+v", got)
	}
	if got = getEarning(t, db, "u1", "s2"); got.Status != dbo4wallet.EarningStatusReleased {
		t.Fatalf("s2 must be released: %+v", got)
	}
	// Even if releaseEarningsTxWorker receives a stale candidate ID for a cancelled earning, it skips it.
	var staleN int
	err = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var txErr error
		staleN, txErr = releaseEarningsTxWorker(facade.NewContextWithUserID(ctx, "u1"), tx, params, []string{"s1"})
		return txErr
	})
	if err != nil || staleN != 0 {
		t.Fatalf("stale releaseEarningsTxWorker on cancelled earning: n=%d err=%v, want 0 nil", staleN, err)
	}
}

func TestCancelEarning_SwitchOnBeforeReleaseAt(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "committedme:EUR", 200)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")

	if _, err := RecordEarning(fctx, serviceRequest("s1", 800, earnRelease)); err != nil {
		t.Fatal(err)
	}

	// Switch ON, 1 microsecond before releaseAt: cancels cleanly.
	params.Started = earnRelease.Add(-time.Microsecond)
	res, err := CancelEarning(fctx, CancelEarningRequest{
		EarningID:      "s1",
		Reason:         "session refunded before hold end",
		ReleaseEnabled: true,
	})
	if err != nil || res.Released || res.Held != 0 {
		t.Fatalf("cancel switch-on before releaseAt: res=%+v err=%v", res, err)
	}
	item := params.User.Data.Wallet["committedme:EUR"]
	if item.Held != 0 || item.Balance != 200 || item.EarnedIn != 0 {
		t.Fatalf("wallet = %+v, want Held=0 Balance=200 EarnedIn=0", item)
	}
	got := getEarning(t, db, "u1", "s1")
	if got.Status != dbo4wallet.EarningStatusCancelled || got.CancelledAt == nil || !got.CancelledAt.Equal(earnRelease.Add(-time.Microsecond)) || got.CancelReason != "session refunded before hold end" {
		t.Fatalf("earning = %+v", got)
	}
	txns, err := ListUserTransactions(fctx, 0)
	if err != nil || len(txns) != 0 {
		t.Fatalf("ledger: %d txns err=%v, want 0", len(txns), err)
	}

	// Past releaseAt, ReleaseDueEarnings skips the cancelled earning.
	params.Started = earnRelease.Add(time.Hour)
	if n, more, err := ReleaseDueEarnings(fctx); err != nil || n != 0 || more {
		t.Fatalf("release after cancel: n=%d more=%v err=%v", n, more, err)
	}
}

func TestCancelEarning_SwitchOnDormantReleaseThenRefuseCommits(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	const userID = "u-dormant-real"
	seedInvoiceUser(t, db, userID)
	ctx := invoiceContext(db, userID)

	now := time.Now().UTC()
	// ReleaseAt is in the past, so when CancelEarning runs with ReleaseEnabled=true,
	// now >= ReleaseAt holds for this still-held (dormant) earning.
	req := RecordEarningRequest{
		EarningID:  "dormant-1",
		Kind:       dbo4wallet.EarningKindService,
		Product:    "committedme",
		ProductRef: "session/dormant-1",
		Currency:   dbo4wallet.EUR,
		Amount:     5000,
		EarnedAt:   now.Add(-2 * time.Hour),
		ReleaseAt:  now.Add(-time.Minute),
	}
	if held, err := RecordEarning(ctx, req); err != nil || held != 5000 {
		t.Fatalf("record dormant: held=%d err=%v", held, err)
	}

	// Inject persistence faults on dormant release path: commit nothing on failure.
	for _, fault := range []string{"set", "insert", "wallet", "commit"} {
		_, err := CancelEarning(invoiceContext(walletFaultDB{db, fault}, userID), CancelEarningRequest{
			EarningID:      "dormant-1",
			Reason:         "late dispute",
			ReleaseEnabled: true,
		})
		if !errors.Is(err, errWalletFault) {
			t.Fatalf("dormant release fault %s: err=%v, want errWalletFault", fault, err)
		}
		if got := readCommittedWallet(t, db, userID, "committedme:EUR"); got.Held != 5000 || got.Balance != 0 || got.EarnedIn != 0 {
			t.Fatalf("dormant release fault %s mutated wallet: %+v", fault, got)
		}
		if e := getEarning(t, db, userID, "dormant-1"); e.Status != dbo4wallet.EarningStatusHeld {
			t.Fatalf("dormant release fault %s mutated earning: %+v", fault, e)
		}
	}

	// Real commit: CancelEarning releases the dormant earning and returns {Released: true}, nil.
	res, err := CancelEarning(ctx, CancelEarningRequest{
		EarningID:      "dormant-1",
		Reason:         "late dispute",
		ReleaseEnabled: true,
	})
	if err != nil {
		t.Fatalf("dormant cancel: err=%v", err)
	}
	if !res.Released || res.Held != 0 {
		t.Fatalf("dormant cancel result = %+v, want {Held:0 Released:true}", res)
	}

	// Verify the release committed to the user record, earning record, and wallet ledger.
	wantWallet := dbo4wallet.WalletItem{Held: 0, Balance: 5000, EarnedIn: 5000}
	if got := readCommittedWallet(t, db, userID, "committedme:EUR"); !reflect.DeepEqual(got, wantWallet) {
		t.Fatalf("committed wallet = %+v, want %+v", got, wantWallet)
	}
	e := getEarning(t, db, userID, "dormant-1")
	if e.Status != dbo4wallet.EarningStatusReleased || e.ReleasedAt == nil || e.CancelledAt != nil || e.CancelReason != "" {
		t.Fatalf("committed earning = %+v, want released", e)
	}
	if err := e.Validate(); err != nil {
		t.Fatalf("released earning must validate: %v", err)
	}
	txns, err := ListUserTransactions(ctx, 0)
	if err != nil || len(txns) != 1 {
		t.Fatalf("ledger: %d txns err=%v, want 1 release credit", len(txns), err)
	}
	if txn := txns[0].Data; txn.Type != dbo4wallet.TransactionTypeCredit || txn.Operation != EarningReleaseOperation || txn.Currency != dbo4wallet.EUR || txn.Amount != 5000 || txn.Balance != 5000 {
		t.Fatalf("ledger txn = %+v", txn)
	}

	// A subsequent cancel now sees Released and returns ErrEarningNotCancellable.
	if _, err := CancelEarning(ctx, CancelEarningRequest{
		EarningID:      "dormant-1",
		Reason:         "retry",
		ReleaseEnabled: true,
	}); !errors.Is(err, ErrEarningNotCancellable) {
		t.Fatalf("second cancel after dormant release: err=%v, want ErrEarningNotCancellable", err)
	}

	// ReleaseDueEarnings releases nothing more.
	if n, more, err := ReleaseDueEarnings(ctx); err != nil || n != 0 || more {
		t.Fatalf("ReleaseDueEarnings after dormant release: n=%d more=%v err=%v", n, more, err)
	}
}

func TestCancelEarning_ExactReleaseAtBoundary(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "committedme:EUR", 0)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")

	if _, err := RecordEarning(fctx, serviceRequest("exact-1", 1500, earnRelease)); err != nil {
		t.Fatal(err)
	}
	// Exactly at now == releaseAt with ReleaseEnabled=true: releases, does not cancel.
	params.Started = earnRelease
	res, err := CancelEarning(fctx, CancelEarningRequest{
		EarningID:      "exact-1",
		Reason:         "boundary test",
		ReleaseEnabled: true,
	})
	if err != nil || !res.Released || res.Held != 0 {
		t.Fatalf("exact boundary cancel: res=%+v err=%v", res, err)
	}
	if item := params.User.Data.Wallet["committedme:EUR"]; item.Held != 0 || item.Balance != 1500 || item.EarnedIn != 1500 {
		t.Fatalf("wallet = %+v", item)
	}
}

func TestCancelEarning_AlreadyReleasedAlreadyCancelledAndMissing(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "committedme:EUR", 0)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")

	// Missing earning returns both ErrEarningNotFound and record.IsNotFound.
	_, err := CancelEarning(fctx, CancelEarningRequest{EarningID: "missing-1", Reason: "nope"})
	if !errors.Is(err, ErrEarningNotFound) || !dalrecord.IsNotFound(err) {
		t.Fatalf("missing earning: err=%v, want ErrEarningNotFound + record.IsNotFound", err)
	}

	// Already released earning returns ErrEarningNotCancellable (whether switch is on or off).
	if _, err := RecordEarning(fctx, serviceRequest("rel-1", 1000, earnRelease)); err != nil {
		t.Fatal(err)
	}
	params.Started = earnRelease
	if n, _, err := ReleaseDueEarnings(fctx); err != nil || n != 1 {
		t.Fatalf("release: n=%d err=%v", n, err)
	}
	for _, enabled := range []bool{false, true} {
		if _, err := CancelEarning(fctx, CancelEarningRequest{EarningID: "rel-1", Reason: "late", ReleaseEnabled: enabled}); !errors.Is(err, ErrEarningNotCancellable) {
			t.Fatalf("cancel already released (ReleaseEnabled=%v): err=%v, want ErrEarningNotCancellable", enabled, err)
		}
	}
	if item := params.User.Data.Wallet["committedme:EUR"]; item.Balance != 1000 || item.EarnedIn != 1000 || item.Held != 0 {
		t.Fatalf("wallet mutated after ErrEarningNotCancellable: %+v", item)
	}

	// Already cancelled earning returns ErrAlreadyProcessed (whether switch is on or off).
	params.Started = earnT0.Add(time.Hour)
	if _, err := RecordEarning(fctx, serviceRequest("can-1", 700, earnRelease)); err != nil {
		t.Fatal(err)
	}
	if res, err := CancelEarning(fctx, CancelEarningRequest{EarningID: "can-1", Reason: "first cancel"}); err != nil || res.Released {
		t.Fatalf("first cancel: res=%+v err=%v", res, err)
	}
	for _, enabled := range []bool{false, true} {
		if _, err := CancelEarning(fctx, CancelEarningRequest{EarningID: "can-1", Reason: "second cancel", ReleaseEnabled: enabled}); !errors.Is(err, ErrAlreadyProcessed) {
			t.Fatalf("second cancel (ReleaseEnabled=%v): err=%v, want ErrAlreadyProcessed", enabled, err)
		}
	}
	if got := getEarning(t, db, "u1", "can-1"); got.CancelReason != "first cancel" {
		t.Fatalf("second cancel mutated reason: %+v", got)
	}
}

func TestCancelEarning_ValidationErrorsAndEdgeCases(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	const userID = "u-cancel-edges"
	params := seedParams(userID, "committedme:EUR", 0)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), userID)

	// Invalid earningIDs.
	for _, bad := range invalidDocumentIDs {
		if _, err := CancelEarning(fctx, CancelEarningRequest{EarningID: bad.id, Reason: "ok"}); err == nil || !contains(err.Error(), "earningID") {
			t.Fatalf("bad earningID %s: %v", bad.name, err)
		}
	}
	// Invalid reasons.
	for _, c := range []struct {
		name   string
		reason string
	}{
		{"empty", ""},
		{"leading space", " refund"},
		{"trailing space", "refund "},
		{"too long", strings.Repeat("a", dbo4wallet.MaxEarningCancelReasonLength+1)},
	} {
		if _, err := CancelEarning(fctx, CancelEarningRequest{EarningID: "e1", Reason: c.reason}); err == nil || !contains(err.Error(), "reason") {
			t.Fatalf("bad reason %s: %v", c.name, err)
		}
	}
	// Direct CancelEarningTx validation failure.
	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, txErr := CancelEarningTx(facade.NewContextWithUserID(ctx, userID), tx, params, CancelEarningRequest{EarningID: "e1", Reason: ""})
		return txErr
	})
	if err == nil || !contains(err.Error(), "reason") {
		t.Fatalf("direct CancelEarningTx invalid reason: %v", err)
	}

	// Max length reason (200 bytes) succeeds.
	if _, err := RecordEarning(fctx, serviceRequest("max-r", 300, earnRelease)); err != nil {
		t.Fatal(err)
	}
	maxReason := strings.Repeat("r", dbo4wallet.MaxEarningCancelReasonLength)
	if res, err := CancelEarning(fctx, CancelEarningRequest{EarningID: "max-r", Reason: maxReason}); err != nil || res.Held != 0 {
		t.Fatalf("max-length reason: res=%+v err=%v", res, err)
	}

	// Held < Amount on cancel path: fail closed with ErrHeldBelowEarning and log error.
	if _, err := RecordEarning(fctx, serviceRequest("low-held", 500, earnRelease)); err != nil {
		t.Fatal(err)
	}
	params.User.Data.Wallet["committedme:EUR"] = dbo4wallet.WalletItem{Held: 100}
	readLogs := captureWalletLogs(t)
	if _, err := CancelEarning(fctx, CancelEarningRequest{EarningID: "low-held", Reason: "refund", ReleaseEnabled: false}); !errors.Is(err, ErrHeldBelowEarning) {
		t.Fatalf("low held on cancel: err=%v, want ErrHeldBelowEarning", err)
	}
	if got := getEarning(t, db, userID, "low-held"); got.Status != dbo4wallet.EarningStatusHeld {
		t.Fatalf("earning mutated on ErrHeldBelowEarning: %+v", got)
	}
	var logged bool
	for _, entry := range readLogs() {
		if entry.severity == logus.SeverityError && contains(entry.message, "low-held") {
			logged = true
			break
		}
	}
	if !logged {
		t.Fatal("expected error log on ErrHeldBelowEarning cancel")
	}

	// Held < Amount on dormant release path: fail closed with ErrHeldBelowEarning.
	params.Started = earnRelease
	if _, err := CancelEarning(fctx, CancelEarningRequest{EarningID: "low-held", Reason: "refund", ReleaseEnabled: true}); !errors.Is(err, ErrHeldBelowEarning) {
		t.Fatalf("low held on dormant release: err=%v, want ErrHeldBelowEarning", err)
	}

	// Unexpected/corrupt earning status (e.g. written out-of-band) fails closed.
	useMemoryUserWorker(t, db, params, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
		return &corruptStatusGetTx{ReadwriteTransaction: tx, status: "unknown_status"}
	})
	if _, err := CancelEarning(fctx, CancelEarningRequest{EarningID: "low-held", Reason: "refund"}); err == nil || !contains(err.Error(), "unexpected earning status") {
		t.Fatalf("corrupt status: err=%v", err)
	}

	// IO errors: tx.Get error and tx.Set error on cancel path.
	params.User.Data.Wallet["committedme:EUR"] = dbo4wallet.WalletItem{Held: 500}
	useMemoryUserWorker(t, db, params, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
		return &faultyGetTx{ReadwriteTransaction: tx, failGet: errors.New("cancel get boom")}
	})
	if _, err := CancelEarning(fctx, CancelEarningRequest{EarningID: "low-held", Reason: "refund"}); err == nil || !contains(err.Error(), "cancel get boom") {
		t.Fatalf("get error: %v", err)
	}

	useMemoryUserWorker(t, db, params, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
		return &faultyGetTx{ReadwriteTransaction: tx, failSet: errors.New("cancel set boom")}
	})
	if _, err := CancelEarning(fctx, CancelEarningRequest{EarningID: "low-held", Reason: "refund", ReleaseEnabled: false}); err == nil || !contains(err.Error(), "cancel set boom") {
		t.Fatalf("set error on cancel: %v", err)
	}
}

func TestCancelEarning_NilWalletAndNonPositiveAmount(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	const userID = "u-cancel-nil-nonpos"
	params := seedParams(userID, "committedme:EUR", 0)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), userID)

	if _, err := RecordEarning(fctx, serviceRequest("pos-1", 500, earnRelease)); err != nil {
		t.Fatal(err)
	}

	// Nil wallet map on ordinary cancel path: initializes map and fails closed with ErrHeldBelowEarning.
	params.User.Data.Wallet = nil
	if _, err := CancelEarning(fctx, CancelEarningRequest{EarningID: "pos-1", Reason: "refund", ReleaseEnabled: false}); !errors.Is(err, ErrHeldBelowEarning) {
		t.Fatalf("nil wallet ordinary cancel: err=%v, want ErrHeldBelowEarning", err)
	}
	if params.User.Data.Wallet == nil {
		t.Fatal("expected nil wallet map to be initialized on ordinary cancel")
	}
	if got := getEarning(t, db, userID, "pos-1"); got.Status != dbo4wallet.EarningStatusHeld || got.CancelledAt != nil || got.CancelReason != "" {
		t.Fatalf("nil wallet ordinary cancel mutated earning: %+v", got)
	}

	// Nil wallet map on dormant release path: initializes map in applyEarningRelease and fails closed.
	params.Started = earnRelease
	params.User.Data.Wallet = nil
	if _, err := CancelEarning(fctx, CancelEarningRequest{EarningID: "pos-1", Reason: "refund", ReleaseEnabled: true}); !errors.Is(err, ErrHeldBelowEarning) {
		t.Fatalf("nil wallet dormant release cancel: err=%v, want ErrHeldBelowEarning", err)
	}
	if params.User.Data.Wallet == nil {
		t.Fatal("expected nil wallet map to be initialized on dormant release cancel")
	}
	if got := getEarning(t, db, userID, "pos-1"); got.Status != dbo4wallet.EarningStatusHeld || got.ReleasedAt != nil {
		t.Fatalf("nil wallet dormant release cancel mutated earning: %+v", got)
	}

	// Stored held earnings with Amount <= 0 fail closed in CancelEarningTx on both
	// ordinary cancel and dormant release paths, with or without a nil wallet map.
	for _, amount := range []int{0, -50} {
		for _, releaseEnabled := range []bool{false, true} {
			for _, nilWallet := range []bool{true, false} {
				if nilWallet {
					params.User.Data.Wallet = nil
				} else {
					params.User.Data.Wallet = map[string]dbo4wallet.WalletItem{"committedme:EUR": {Held: 500, Balance: 100, EarnedIn: 100}}
				}
				var wrapped *corruptAmountGetTx
				useMemoryUserWorker(t, db, params, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
					wrapped = &corruptAmountGetTx{ReadwriteTransaction: tx, amount: amount}
					return wrapped
				})
				if _, err := CancelEarning(fctx, CancelEarningRequest{EarningID: "pos-1", Reason: "refund", ReleaseEnabled: releaseEnabled}); err == nil || !contains(err.Error(), "non-positive amount") {
					t.Fatalf("cancel amount=%d (nilWallet=%v, releaseEnabled=%v): err=%v, want non-positive amount error", amount, nilWallet, releaseEnabled, err)
				}
				if wrapped.writeCalls != 0 {
					t.Fatalf("cancel amount=%d (nilWallet=%v, releaseEnabled=%v) attempted %d writes", amount, nilWallet, releaseEnabled, wrapped.writeCalls)
				}
				if !nilWallet {
					if got := params.User.Data.Wallet["committedme:EUR"]; got.Held != 500 || got.Balance != 100 || got.EarnedIn != 100 {
						t.Fatalf("cancel amount=%d (releaseEnabled=%v) mutated wallet: %+v", amount, releaseEnabled, got)
					}
				}
				if got := getEarning(t, db, userID, "pos-1"); got.Status != dbo4wallet.EarningStatusHeld || got.CancelledAt != nil || got.CancelReason != "" || got.ReleasedAt != nil {
					t.Fatalf("cancel amount=%d (releaseEnabled=%v) mutated earning: %+v", amount, releaseEnabled, got)
				}
			}
		}
	}
	txns, err := ListUserTransactions(fctx, 0)
	if err != nil || len(txns) != 0 {
		t.Fatalf("non-positive amount cancel wrote ledger: %d txns err=%v", len(txns), err)
	}
}

func TestCancelEarning_OrdinaryCancelRealPersistenceFaults(t *testing.T) {
	for _, tc := range []struct {
		name           string
		userID         string
		earningID      string
		releaseOffset  time.Duration
		releaseEnabled bool
	}{
		{
			name:           "SwitchOnBeforeReleaseAt",
			userID:         "u-cancel-fault-on",
			earningID:      "cancel-fault-on-1",
			releaseOffset:  24 * time.Hour,
			releaseEnabled: true,
		},
		{
			name:           "SwitchOffPastReleaseAt",
			userID:         "u-cancel-fault-off",
			earningID:      "cancel-fault-off-1",
			releaseOffset:  -time.Hour,
			releaseEnabled: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			seedInvoiceUser(t, db, tc.userID)
			ctx := invoiceContext(db, tc.userID)

			now := time.Now().UTC()
			req := RecordEarningRequest{
				EarningID:  tc.earningID,
				Kind:       dbo4wallet.EarningKindService,
				Product:    "committedme",
				ProductRef: "session/" + tc.earningID,
				Currency:   dbo4wallet.EUR,
				Amount:     1500,
				EarnedAt:   now.Add(-2 * time.Hour),
				ReleaseAt:  now.Add(tc.releaseOffset),
			}
			if held, err := RecordEarning(ctx, req); err != nil || held != 1500 {
				t.Fatalf("record earning: held=%d err=%v", held, err)
			}
			wantHeld := dbo4wallet.WalletItem{Held: 1500, Balance: 0, EarnedIn: 0}

			for _, fault := range []string{"set", "wallet", "commit"} {
				_, err := CancelEarning(invoiceContext(walletFaultDB{db, fault}, tc.userID), CancelEarningRequest{
					EarningID:      tc.earningID,
					Reason:         "ordinary cancel persistence fault",
					ReleaseEnabled: tc.releaseEnabled,
				})
				if !errors.Is(err, errWalletFault) {
					t.Fatalf("cancel fault %s: err=%v, want errWalletFault", fault, err)
				}
				if got := readCommittedWallet(t, db, tc.userID, "committedme:EUR"); !reflect.DeepEqual(got, wantHeld) {
					t.Fatalf("cancel fault %s mutated committed wallet: got=%+v want=%+v", fault, got, wantHeld)
				}
				e := getEarning(t, db, tc.userID, tc.earningID)
				if e.Status != dbo4wallet.EarningStatusHeld || e.CancelledAt != nil || e.CancelReason != "" || e.ReleasedAt != nil {
					t.Fatalf("cancel fault %s mutated earning: %+v", fault, e)
				}
				txns, err := ListUserTransactions(ctx, 0)
				if err != nil || len(txns) != 0 {
					t.Fatalf("cancel fault %s wrote ledger: %d txns err=%v", fault, len(txns), err)
				}
			}

			// Verify ordinary cancel succeeds cleanly once faults are removed.
			res, err := CancelEarning(ctx, CancelEarningRequest{
				EarningID:      tc.earningID,
				Reason:         "ordinary cancel commit",
				ReleaseEnabled: tc.releaseEnabled,
			})
			if err != nil || res.Released || res.Held != 0 {
				t.Fatalf("cancel commit: res=%+v err=%v", res, err)
			}
			if got := readCommittedWallet(t, db, tc.userID, "committedme:EUR"); !reflect.DeepEqual(got, dbo4wallet.WalletItem{}) {
				t.Fatalf("committed wallet after cancel: %+v", got)
			}
			e := getEarning(t, db, tc.userID, tc.earningID)
			if e.Status != dbo4wallet.EarningStatusCancelled || e.CancelledAt == nil || e.CancelReason != "ordinary cancel commit" || e.ReleasedAt != nil {
				t.Fatalf("committed earning after cancel: %+v", e)
			}
			txns, err := ListUserTransactions(ctx, 0)
			if err != nil || len(txns) != 0 {
				t.Fatalf("ledger after ordinary cancel: %d txns err=%v", len(txns), err)
			}
		})
	}
}
