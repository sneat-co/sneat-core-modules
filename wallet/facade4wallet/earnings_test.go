package facade4wallet

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

// TestMain is the network guard for this package: money tests run against the
// in-memory database only, and any attempt to reach the network fails loudly.
func TestMain(m *testing.M) {
	http.DefaultTransport = &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("network access is forbidden in wallet tests")
	}}
	os.Exit(m.Run())
}

func TestNetworkGuard(t *testing.T) {
	resp, err := http.Get("http://example.invalid/")
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("network guard did not block an HTTP request")
	}
}

var (
	earnT0      = time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)
	earnRelease = earnT0.Add(30 * 24 * time.Hour)
)

func referralRequest(id string) RecordEarningRequest {
	return RecordEarningRequest{
		EarningID:    id,
		Kind:         dbo4wallet.EarningKindReferralCommission,
		Product:      "askstage",
		ProductRef:   "attr-9/" + id,
		Currency:     dbo4wallet.EUR,
		Amount:       1000,
		BaseAfterVat: 10000,
		RateBP:       1000,
		EarnedAt:     earnT0,
		ReleaseAt:    earnRelease,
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
	t.Cleanup(func() { dal4userus.RunUserWorker = orig })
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
	params := seedParams("u1", "EUR", 500)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")

	held, err := RecordEarning(fctx, referralRequest("e1"))
	if err != nil || held != 1000 {
		t.Fatalf("record: held=%d err=%v", held, err)
	}
	item := params.User.Data.Wallet["EUR"]
	if item.Balance != 500 || item.Held != 1000 || item.CashIn != 0 || item.EarnedIn != 0 {
		t.Fatalf("wallet item = %+v, want balance 500 (unchanged), held 1000", item)
	}
	got := getEarning(t, db, "u1", "e1")
	if got.Status != dbo4wallet.EarningStatusHeld || !got.RecordedAt.Equal(params.Started) || got.Amount != 1000 {
		t.Fatalf("stored earning = %+v", got)
	}
	// A held earning is not spendable: the one balance is still 500.
	if _, err = SpendFromUserWallet(fctx, WalletMoveRequest{Currency: "EUR", Amount: 600, IdempotencyKey: "fee:1", Operation: "show-fee"}); !errors.Is(err, ErrInsufficientFunds) {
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
	changed.Amount, changed.BaseAfterVat = 2000, 20000
	if _, err := RecordEarning(fctx, changed); !errors.Is(err, ErrEarningConflict) {
		t.Fatalf("different replay: err=%v, want ErrEarningConflict", err)
	}
	if held := params.User.Data.Wallet["EUR"].Held; held != 1000 {
		t.Fatalf("held = %d after replays, want 1000", held)
	}
}

func TestRecordEarning_Refusals(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "", 0)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")

	noID := referralRequest("")
	if _, err := RecordEarning(fctx, noID); err == nil || !contains(err.Error(), "earningID") {
		t.Fatalf("no id: %v", err)
	}
	vatInclusive := referralRequest("e2")
	vatInclusive.Amount = 1230 // 10% of the VAT-inclusive €123.00
	if _, err := RecordEarning(fctx, vatInclusive); err == nil || !contains(err.Error(), "amount") {
		t.Fatalf("VAT-inclusive commission: %v", err)
	}
	future := referralRequest("e3")
	future.EarnedAt = params.Started.Add(time.Minute)
	future.ReleaseAt = future.EarnedAt.Add(time.Hour)
	if _, err := RecordEarning(fctx, future); err == nil || !contains(err.Error(), "earnedAt") {
		t.Fatalf("future earnedAt: %v", err)
	}
	if params.User.Data.Wallet != nil && params.User.Data.Wallet["EUR"].Held != 0 {
		t.Fatalf("refused earnings changed the wallet: %+v", params.User.Data.Wallet)
	}
}

// faultyGetTx injects failures on Get / GetMulti / Set.
type faultyGetTx struct {
	dal.ReadwriteTransaction
	failGet      error
	failGetMulti error
	failSet      error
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
	params := seedParams("u1", "EUR", 0)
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
	if n, err := ReleaseDueEarnings(fctx); err != nil || n != 0 {
		t.Fatalf("early release: n=%d err=%v", n, err)
	}

	params.Started = earnRelease // inclusive: released when now >= releaseAt
	n, err := ReleaseDueEarnings(fctx)
	if err != nil || n != 2 {
		t.Fatalf("release: n=%d err=%v", n, err)
	}
	item := params.User.Data.Wallet["EUR"]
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
	if n, err = ReleaseDueEarnings(fctx); err != nil || n != 0 {
		t.Fatalf("replay: n=%d err=%v", n, err)
	}

	// The one balance pays a show fee and a payout from released earnings.
	if _, err = SpendFromUserWallet(fctx, WalletMoveRequest{Currency: "EUR", Amount: 2000, IdempotencyKey: "fee:1", Operation: "show-fee"}); err != nil {
		t.Fatalf("show fee from released earnings: %v", err)
	}
	if _, err = WithdrawFromUserWallet(fctx, WalletMoveRequest{Currency: "EUR", Amount: 14000, IdempotencyKey: "payout:1", Operation: "payout"}); err != nil {
		t.Fatalf("payout of released earnings (top-ups + released): %v", err)
	}
	if _, err = WithdrawFromUserWallet(fctx, WalletMoveRequest{Currency: "EUR", Amount: 1, IdempotencyKey: "payout:2", Operation: "payout"}); !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("over-withdraw: err=%v", err)
	}
}

func TestWithdraw_CeilingIsTopUpsPlusReleased(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 3000)
	item := params.User.Data.Wallet["EUR"]
	item.CashIn, item.EarnedIn = 1000, 1000 // €10 topped up, €10 released, €10 promotional credit
	params.User.Data.Wallet["EUR"] = item
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")

	if _, err := WithdrawFromUserWallet(fctx, WalletMoveRequest{Currency: "EUR", Amount: 2001, IdempotencyKey: "w1", Operation: "payout"}); !errors.Is(err, ErrWithdrawalExceedsPaidIn) {
		t.Fatalf("credit must stay non-withdrawable: err=%v", err)
	}
	if _, err := WithdrawFromUserWallet(fctx, WalletMoveRequest{Currency: "EUR", Amount: 2000, IdempotencyKey: "w2", Operation: "payout"}); err != nil {
		t.Fatalf("top-ups + released: %v", err)
	}
}

func TestReleaseDueEarnings_Errors(t *testing.T) {
	if _, err := ReleaseDueEarnings(facade.NewContextWithUserID(withDB(nil, errors.New("no db")), "u1")); err == nil {
		t.Fatal("want db error")
	}
	qctx := facade.NewContextWithUserID(withDB(faultyQueryDB{DB: sneatcoretesting.NewMemoryDB(), err: errors.New("query boom")}, nil), "u1")
	if _, err := ReleaseDueEarnings(qctx); err == nil || !contains(err.Error(), "query boom") {
		t.Fatalf("want query error, got %v", err)
	}

	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 0)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")
	if n, err := ReleaseDueEarnings(fctx); err != nil || n != 0 {
		t.Fatalf("no earnings: n=%d err=%v", n, err)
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
		params.User.Data.Wallet["EUR"] = dbo4wallet.WalletItem{Held: 1000}
		useMemoryUserWorker(t, db, params, c.wrap)
		if _, err := ReleaseDueEarnings(fctx); err == nil || !contains(err.Error(), name) {
			t.Fatalf("%s: got %v", name, err)
		}
	}
}

func TestReleaseEarningsTxWorker_Edges(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 0)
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
}
