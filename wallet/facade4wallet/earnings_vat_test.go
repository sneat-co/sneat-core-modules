package facade4wallet

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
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

func vatRequest(id string, amount int, vatPercent string, releaseAt time.Time) RecordEarningRequest {
	r := serviceRequest(id, amount, releaseAt)
	r.VatPercent = vatPercent
	return r
}

func TestRecordEarning_VatOnTop_ReleaseAndCancelMoveTheCredit(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "committedme:EUR", 0)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")

	// 4000 at 23% -> VAT 920, credit 4920; EarnedIn is unchanged while held.
	held, err := RecordEarning(fctx, vatRequest("a", 4000, "23", earnRelease))
	if err != nil || held != 4920 {
		t.Fatalf("held=%d err=%v, want 4920", held, err)
	}
	got := getEarning(t, db, "u1", "a")
	if got.Amount != 4000 || got.VatPercent != "23" || got.VatMinor != 920 || got.Credit() != 4920 {
		t.Fatalf("stored earning = %+v", got)
	}
	if item := params.User.Data.Wallet["committedme:EUR"]; item.Held != 4920 || item.Balance != 0 || item.EarnedIn != 0 {
		t.Fatalf("wallet after record = %+v", item)
	}

	// An unconfirmed rate beside it: credit is the amount, vatPercent "" / 0.
	if held, err = RecordEarning(fctx, vatRequest("b", 1000, "", earnRelease.Add(24*time.Hour))); err != nil || held != 5920 {
		t.Fatalf("held=%d err=%v, want 5920", held, err)
	}
	if b := getEarning(t, db, "u1", "b"); b.VatPercent != "" || b.VatMinor != 0 {
		t.Fatalf("unconfirmed earning = %+v", b)
	}

	// Cancel before release lowers Held by the credit, not the amount.
	res, err := CancelEarning(fctx, CancelEarningRequest{EarningID: "b", Reason: "refund"})
	if err != nil || res.Held != 4920 {
		t.Fatalf("cancel b: %+v %v", res, err)
	}
	if _, err = RecordEarning(fctx, vatRequest("c", 4000, "23", earnRelease.Add(48*time.Hour))); err != nil {
		t.Fatal(err)
	}
	res, err = CancelEarning(fctx, CancelEarningRequest{EarningID: "c", Reason: "refund"})
	if err != nil || res.Held != 4920 {
		t.Fatalf("cancel c: %+v %v", res, err)
	}
	if item := params.User.Data.Wallet["committedme:EUR"]; item.Held != 4920 || item.Balance != 0 || item.EarnedIn != 0 {
		t.Fatalf("wallet after cancels = %+v", item)
	}

	// Release moves the credit into Balance and EarnedIn, and the ledger shows it.
	params.Started = earnRelease.Add(time.Hour)
	n, _, err := ReleaseDueEarnings(withNow(t, fctx, params.Started))
	if err != nil || n != 1 {
		t.Fatalf("release n=%d err=%v", n, err)
	}
	if item := params.User.Data.Wallet["committedme:EUR"]; item.Held != 0 || item.Balance != 4920 || item.EarnedIn != 4920 {
		t.Fatalf("wallet after release = %+v", item)
	}
	txns, err := ListUserTransactions(fctx, 0)
	if err != nil || len(txns) != 1 || txns[0].Data.Amount != 4920 || txns[0].Data.Balance != 4920 {
		t.Fatalf("ledger = %+v err=%v", txns, err)
	}

	// Cancelling past the hold with release on releases the credit (dormant payee).
	if _, err = RecordEarning(fctx, vatRequest("d", 1000, "23", earnRelease.Add(2*time.Hour))); err != nil {
		t.Fatal(err)
	}
	params.Started = earnRelease.Add(3 * time.Hour)
	res, err = CancelEarning(fctx, CancelEarningRequest{EarningID: "d", Reason: "late", ReleaseEnabled: true})
	if err != nil || !res.Released || res.Held != 0 {
		t.Fatalf("dormant cancel: %+v %v", res, err)
	}
	if item := params.User.Data.Wallet["committedme:EUR"]; item.Balance != 4920+1230 || item.EarnedIn != 4920+1230 {
		t.Fatalf("wallet after dormant release = %+v", item)
	}
}

// withNow keeps ReleaseDueEarnings' pre-transaction due query on the test clock.
func withNow(t *testing.T, ctx facade.ContextWithUser, now time.Time) facade.ContextWithUser {
	t.Helper()
	prev := earningsNow
	earningsNow = func() time.Time { return now }
	t.Cleanup(func() { earningsNow = prev })
	return ctx
}

func TestRecordEarning_VatRounding(t *testing.T) {
	for _, c := range []struct {
		amount     int
		percent    string
		vat, total int
	}{
		{2, "23", 0, 2},
		{3, "23", 1, 4},
		{4000, "13.55", 542, 4542},
		{4000, "0", 0, 4000},
		{4000, "100", 4000, 8000},
	} {
		db := sneatcoretesting.NewMemoryDB()
		params := seedParams("u1", "", 0)
		params.Started = earnT0.Add(time.Hour)
		useMemoryUserWorker(t, db, params, nil)
		fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")
		held, err := RecordEarning(fctx, vatRequest("r", c.amount, c.percent, earnRelease))
		if err != nil || held != c.total {
			t.Fatalf("%d@%s held=%d err=%v, want %d", c.amount, c.percent, held, err, c.total)
		}
		if got := getEarning(t, db, "u1", "r"); got.VatMinor != c.vat || got.VatPercent != c.percent {
			t.Fatalf("%d@%s stored %+v, want vat %d", c.amount, c.percent, got, c.vat)
		}
	}
}

func TestRecordEarning_VatPercentRefused(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "", 0)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")
	for _, bad := range []string{"-1", "23.001", "100.01", "1e2", "1,5", " 23", "23%", "abc"} {
		if _, err := RecordEarning(fctx, vatRequest("x", 4000, bad, earnRelease)); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	if _, err := RecordEarning(fctx, vatRequest("x", 4000, "23", earnRelease)); err != nil {
		t.Fatalf("nothing may have been stored by the refusals: %v", err)
	}
}

func TestRecordEarningResultTx_ReplayAfterRateChangeMovesNothing(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	const userID = "u-vat-replay"
	seedInvoiceUser(t, db, userID)
	fctx := invoiceContext(db, userID)
	now := time.Now().UTC()
	mk := func(percent string) RecordEarningRequest {
		r := vatRequest("rep-1", 4000, percent, now.Add(24*time.Hour))
		r.EarnedAt = now.Add(-2 * time.Hour)
		return r
	}
	run := func(r RecordEarningRequest) (res RecordEarningResult, err error) {
		err = facade.RunReadwriteTransaction(fctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			cu := facade.NewContextWithUser(ctx, fctx.User())
			return dal4userus.RunUserWorkerTx(cu, tx, fctx.User(), true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
				var txErr error
				res, txErr = RecordEarningResultTx(ctx, tx, params, r)
				return txErr
			})
		})
		return res, err
	}
	res, err := run(mk("23"))
	if err != nil || res.Held != 4920 || res.VatPercent != "23" || res.VatMinor != 920 || res.Credit != 4920 {
		t.Fatalf("first = %+v err=%v", res, err)
	}
	// The supplier changed the rate to 20% (or lost confirmation): replay returns the stored values.
	for _, p := range []string{"20", "", "bad"} {
		res, err = run(mk(p))
		if p == "bad" {
			if err == nil || errors.Is(err, ErrAlreadyProcessed) {
				t.Fatalf("an invalid rate is refused even on replay: %v", err)
			}
			continue
		}
		if !errors.Is(err, ErrAlreadyProcessed) || res.VatPercent != "23" || res.VatMinor != 920 || res.Credit != 4920 || res.Held != 0 {
			t.Fatalf("replay at %q = %+v err=%v", p, res, err)
		}
	}
	// A different reported field is still a conflict.
	other := mk("23")
	other.Amount = 4001
	if _, err = run(other); !errors.Is(err, ErrEarningConflict) {
		t.Fatalf("err=%v, want conflict", err)
	}
	if e := getEarning(t, db, userID, "rep-1"); e.VatPercent != "23" || e.VatMinor != 920 {
		t.Fatalf("stored earning changed: %+v", e)
	}
}

func TestEarnings_LegacyWithoutVatFieldsCreditsAmount(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "committedme:EUR", 0)
	item := params.User.Data.Wallet["committedme:EUR"]
	item.Held = 700
	params.User.Data.Wallet["committedme:EUR"] = item
	params.Started = earnRelease.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")
	legacy := &dbo4wallet.EarningDbo{
		Kind: dbo4wallet.EarningKindService, Product: "committedme", ProductRef: "session/legacy", Currency: dbo4wallet.EUR,
		Amount: 700, EarnedAt: earnT0, ReleaseAt: earnRelease, RecordedAt: earnT0, Status: dbo4wallet.EarningStatusHeld,
	}
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, dal4wallet.NewEarningEntry("u1", "legacy", legacy).Record)
	}); err != nil {
		t.Fatal(err)
	}
	// An equal replay of a legacy earning reports it as unconfirmed.
	var res RecordEarningResult
	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var txErr error
		res, txErr = RecordEarningResultTx(facade.NewContextWithUserID(ctx, "u1"), tx, params, vatRequest("legacy", 700, "23", earnRelease))
		return txErr
	})
	if !errors.Is(err, ErrAlreadyProcessed) || res.VatPercent != "" || res.VatMinor != 0 || res.Credit != 700 {
		t.Fatalf("legacy replay = %+v err=%v", res, err)
	}
	n, _, err := ReleaseDueEarnings(withNow(t, fctx, params.Started))
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if got := params.User.Data.Wallet["committedme:EUR"]; got.Held != 0 || got.Balance != 700 || got.EarnedIn != 700 {
		t.Fatalf("wallet = %+v", got)
	}
}

func TestWithdraw_CeilingIncludesReleasedVat(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "committedme:EUR", 3000)
	params.Started = earnRelease.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")
	if _, err := RecordEarning(fctx, vatRequest("w", 1000, "23", earnRelease)); err != nil {
		t.Fatal(err)
	}
	if n, _, err := ReleaseDueEarnings(withNow(t, fctx, params.Started)); err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	// A second release finds nothing due and leaves the wallet unchanged.
	before := params.User.Data.Wallet["committedme:EUR"]
	if n, _, err := ReleaseDueEarnings(fctx); err != nil || n != 0 || !reflect.DeepEqual(params.User.Data.Wallet["committedme:EUR"], before) {
		t.Fatalf("second release n=%d err=%v wallet=%+v want %+v", n, err, params.User.Data.Wallet["committedme:EUR"], before)
	}
	if _, err := WithdrawFromUserWallet(fctx, WalletMoveRequest{Product: "committedme", Currency: "EUR", Amount: 1231, IdempotencyKey: "w1", Operation: "payout"}); !errors.Is(err, ErrWithdrawalExceedsPaidIn) {
		t.Fatalf("above the VAT-inclusive EarnedIn: err=%v", err)
	}
	if _, err := WithdrawFromUserWallet(fctx, WalletMoveRequest{Product: "committedme", Currency: "EUR", Amount: 1230, IdempotencyKey: "w2", Operation: "payout"}); err != nil {
		t.Fatalf("VAT-inclusive earned amount is withdrawable: %v", err)
	}
}

func TestRecordEarning_VatCreditOverflowsHeld(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "committedme:EUR", 0)
	item := params.User.Data.Wallet["committedme:EUR"]
	item.Held = int(^uint(0)>>1) - 1100 // room for the amount (1000), not for the credit (1230)
	params.User.Data.Wallet["committedme:EUR"] = item
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")
	if _, err := RecordEarning(fctx, vatRequest("o", 1000, "23", earnRelease)); err == nil {
		t.Fatal("credit above the held ceiling must be refused")
	}
}

func TestRecordEarning_ReplayAtCreditBoundary(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "", 0)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")
	big := int(^uint(0)>>1)/2 + 1
	if _, err := RecordEarning(fctx, vatRequest("big", big, "0", earnRelease)); err != nil {
		t.Fatal(err)
	}
	// Replay at 100%: the credit would overflow, but a replay computes nothing.
	if _, err := RecordEarning(fctx, vatRequest("big", big, "100", earnRelease)); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("err=%v, want ErrAlreadyProcessed", err)
	}
	// A NEW earning at that boundary is refused.
	if _, err := RecordEarning(fctx, vatRequest("big2", big, "100", earnRelease)); err == nil {
		t.Fatal("credit overflow on a new earning must be refused")
	}
}

func TestRecordEarning_BadRateIsBadRequestEvenOnReplay(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "", 0)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")
	_, err := RecordEarning(fctx, vatRequest("bad", 100, "1e2", earnRelease))
	if err == nil || !strings.Contains(err.Error(), "vatPercent") || errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("err=%v", err)
	}
}

func TestRecordEarning_StoresCanonicalRate(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "", 0)
	params.Started = earnT0.Add(time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")
	for i, in := range []string{"23.0", "23.00"} {
		id := fmt.Sprintf("c%d", i)
		if _, err := RecordEarning(fctx, vatRequest(id, 4000, in, earnRelease)); err != nil {
			t.Fatal(err)
		}
		if got := getEarning(t, db, "u1", id); got.VatPercent != "23" || got.VatMinor != 920 {
			t.Fatalf("stored %+v", got)
		}
	}
}

// corruptVatTx simulates an out-of-band stored earning with inconsistent VAT.
type corruptVatTx struct {
	dal.ReadwriteTransaction
	mutate func(*dbo4wallet.EarningDbo)
}

func (t *corruptVatTx) Get(ctx context.Context, r dalrecord.Record) error {
	if err := t.ReadwriteTransaction.Get(ctx, r); err != nil {
		return err
	}
	if e, ok := r.Data().(*dbo4wallet.EarningDbo); ok {
		t.mutate(e)
	}
	return nil
}

func (t *corruptVatTx) GetMulti(ctx context.Context, rs []dalrecord.Record) error {
	if err := t.ReadwriteTransaction.GetMulti(ctx, rs); err != nil {
		return err
	}
	for _, r := range rs {
		if e, ok := r.Data().(*dbo4wallet.EarningDbo); ok {
			t.mutate(e)
		}
	}
	return nil
}

func TestEarnings_CorruptStoredVatRefusedOnCancelAndRelease(t *testing.T) {
	for name, mutate := range map[string]func(*dbo4wallet.EarningDbo){
		"negative":     func(e *dbo4wallet.EarningDbo) { e.VatMinor = -5 },
		"above amount": func(e *dbo4wallet.EarningDbo) { e.VatMinor = e.Amount + 1 },
		"inconsistent": func(e *dbo4wallet.EarningDbo) { e.VatPercent, e.VatMinor = "23", 1 },
		"bad rate":     func(e *dbo4wallet.EarningDbo) { e.VatPercent = "1e2" },
	} {
		t.Run(name, func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			params := seedParams("u1", "committedme:EUR", 0)
			params.Started = earnT0.Add(time.Hour)
			useMemoryUserWorker(t, db, params, nil)
			fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")
			if _, err := RecordEarning(fctx, vatRequest("x", 1000, "", earnRelease)); err != nil {
				t.Fatal(err)
			}
			params.Started = earnRelease.Add(time.Hour)
			useMemoryUserWorker(t, db, params, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
				return &corruptVatTx{ReadwriteTransaction: tx, mutate: mutate}
			})
			if _, err := CancelEarning(fctx, CancelEarningRequest{EarningID: "x", Reason: "r"}); err == nil || !strings.Contains(err.Error(), "VAT") && !strings.Contains(err.Error(), "vatMinor") {
				t.Fatalf("cancel err=%v", err)
			}
			if _, _, err := ReleaseDueEarnings(fctx); err == nil || !strings.Contains(err.Error(), "VAT") && !strings.Contains(err.Error(), "vatMinor") {
				t.Fatalf("release err=%v", err)
			}
			if got := params.User.Data.Wallet["committedme:EUR"]; got.Held != 1000 || got.Balance != 0 {
				t.Fatalf("wallet moved: %+v", got)
			}
		})
	}
}
