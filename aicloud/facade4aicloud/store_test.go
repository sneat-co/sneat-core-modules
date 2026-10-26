// Copyright 2026 Sneat.app

package facade4aicloud

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"go.uber.org/mock/gomock"
)

var fixedNow = time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)

func TestNewStore(t *testing.T) {
	if s := NewStore(); s == nil {
		t.Fatal("NewStore returned nil")
	}
}

func TestStore_Allowance_notFoundIsZeroUsage(t *testing.T) {
	ctrl := gomock.NewController(t)
	db := mock_dal.NewMockBackend(ctrl)
	db.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	db.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rec record.Record) error {
		rec.SetError(record.ErrRecordNotFound)
		return record.ErrRecordNotFound
	})
	ctx := facade.WithSneatDB(context.Background(), dal.NewDB(db))

	got, err := (Store{}).Allowance(ctx, "u1", "sneat", 1000, fixedNow)
	if err != nil {
		t.Fatalf("Allowance: %v", err)
	}
	if got.Used != 0 || got.Limit != 1000 || got.Unit != "tokens" {
		t.Errorf("got %+v", got)
	}
}

func TestStore_Allowance_dbError(t *testing.T) {
	wantErr := errors.New("no db")
	ctx := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) { return nil, wantErr })
	if _, err := (Store{}).Allowance(ctx, "u1", "sneat", 1000, fixedNow); !errors.Is(err, wantErr) {
		t.Fatalf("got %v, want %v", err, wantErr)
	}
}

// TestStore_Allowance_getNonNotFoundError pins the branch that distinguishes
// "no document yet" (record.IsNotFound, treated as zero usage) from a real
// backend error (propagated).
func TestStore_Allowance_getNonNotFoundError(t *testing.T) {
	ctrl := gomock.NewController(t)
	db := mock_dal.NewMockBackend(ctrl)
	db.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	wantErr := errors.New("firestore unavailable")
	db.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rec record.Record) error {
		rec.SetError(wantErr)
		return wantErr
	})
	ctx := facade.WithSneatDB(context.Background(), dal.NewDB(db))

	if _, err := (Store{}).Allowance(ctx, "u1", "sneat", 1000, fixedNow); !errors.Is(err, wantErr) {
		t.Fatalf("got %v, want %v", err, wantErr)
	}
}

// TestStore_Consume_getNonNotFoundError pins the same real-error/not-found
// distinction inside the read-write transaction's Get.
func TestStore_Consume_getNonNotFoundError(t *testing.T) {
	ctrl := gomock.NewController(t)
	db := mock_dal.NewMockBackend(ctrl)
	db.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	ctx := facade.WithSneatDB(context.Background(), dal.NewDB(db))
	wantErr := errors.New("firestore unavailable")

	db.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, worker dal.RWTxWorker, _ ...dal.TransactionOption) error {
			tx := mock_dal.NewMockReadwriteTransaction(ctrl)
			tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rec record.Record) error {
				rec.SetError(wantErr)
				return wantErr
			})
			return worker(ctx, tx)
		})

	if _, err := (Store{}).Consume(ctx, "u1", "sneat", 100, 1000, fixedNow); !errors.Is(err, wantErr) {
		t.Fatalf("got %v, want %v", err, wantErr)
	}
}

// TestStore_Consume_validateErrorPropagates pins two branches at once: the
// dbo.Validate() failure inside the transaction worker, and the outer
// RunReadwriteTransaction error path that propagates whatever the worker
// returned (Consume's own `if err != nil` after the transaction call).
// TokensUsed comes back negative from a (simulated) corrupted existing
// record, and tokens<=0 in this call means Consume never adds anything to
// fix it up, so Validate() must reject it before Set is ever called.
func TestStore_Consume_validateErrorPropagates(t *testing.T) {
	ctrl := gomock.NewController(t)
	db := mock_dal.NewMockBackend(ctrl)
	db.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	ctx := facade.WithSneatDB(context.Background(), dal.NewDB(db))

	db.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, worker dal.RWTxWorker, _ ...dal.TransactionOption) error {
			tx := mock_dal.NewMockReadwriteTransaction(ctrl)
			tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rec record.Record) error {
				dbo := rec.Data().(*dbo4aicloud.AllowanceDbo)
				dbo.TokensUsed = -5
				rec.SetError(nil)
				return nil
			})
			// Set must never be called — Validate() fails first.
			return worker(ctx, tx)
		})

	if _, err := (Store{}).Consume(ctx, "u1", "sneat", 0, 1000, fixedNow); err == nil {
		t.Fatal("expected Consume to propagate the dbo.Validate() error, got nil")
	}
}

func TestStore_Consume_incrementsExistingCounter(t *testing.T) {
	ctrl := gomock.NewController(t)
	db := mock_dal.NewMockBackend(ctrl)
	db.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	ctx := facade.WithSneatDB(context.Background(), dal.NewDB(db))

	db.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, worker dal.RWTxWorker, _ ...dal.TransactionOption) error {
			tx := mock_dal.NewMockReadwriteTransaction(ctrl)
			tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rec record.Record) error {
				dbo := rec.Data().(*dbo4aicloud.AllowanceDbo)
				dbo.TokensUsed = 500
				rec.SetError(nil)
				return nil
			})
			tx.EXPECT().Set(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rec record.Record) error {
				dbo := rec.Data().(*dbo4aicloud.AllowanceDbo)
				if dbo.TokensUsed != 600 {
					t.Errorf("TokensUsed before Set = %d, want 600 (500 existing + 100 consumed)", dbo.TokensUsed)
				}
				return nil
			})
			return worker(ctx, tx)
		})

	got, err := (Store{}).Consume(ctx, "u1", "sneat", 100, 1000, fixedNow)
	if err != nil {
		t.Fatalf("Consume: %v", err)
	}
	if got.Used != 600 {
		t.Errorf("Used = %d, want 600", got.Used)
	}
	if got.ResetsAt.IsZero() || !got.ResetsAt.After(fixedNow) {
		t.Errorf("ResetsAt = %v, want after %v", got.ResetsAt, fixedNow)
	}
}

func TestStore_Consume_zeroTokensStillReturnsAllowance(t *testing.T) {
	ctrl := gomock.NewController(t)
	db := mock_dal.NewMockBackend(ctrl)
	db.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	ctx := facade.WithSneatDB(context.Background(), dal.NewDB(db))

	db.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, worker dal.RWTxWorker, _ ...dal.TransactionOption) error {
			tx := mock_dal.NewMockReadwriteTransaction(ctrl)
			tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rec record.Record) error {
				rec.SetError(record.ErrRecordNotFound)
				return record.ErrRecordNotFound
			})
			tx.EXPECT().Set(gomock.Any(), gomock.Any()).Return(nil)
			return worker(ctx, tx)
		})

	got, err := (Store{}).Consume(ctx, "u1", "sneat", 0, 1000, fixedNow)
	if err != nil {
		t.Fatalf("Consume: %v", err)
	}
	if got.Used != 0 {
		t.Errorf("Used = %d, want 0", got.Used)
	}
}

// ---- Reserve and Settle ----

func TestStore_Reserve_checkAndAddOnTheInMemoryDB(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	s := Store{}
	// 3 x 400 against a ceiling of 1000: the third does not fit and changes nothing.
	for i, want := range []bool{true, true, false} {
		a, ok, err := s.Reserve(ctx, "_all", "datatug-demo", 400, 1000, fixedNow)
		if err != nil || ok != want {
			t.Fatalf("reserve %d: ok=%v want %v err=%v", i+1, ok, want, err)
		}
		if wantUsed := []int64{400, 800, 800}[i]; a.Used != wantUsed || a.Limit != 1000 {
			t.Errorf("reserve %d: allowance %+v, want used %d", i+1, a, wantUsed)
		}
	}
	got, err := s.Allowance(ctx, "_all", "datatug-demo", 1000, fixedNow)
	if err != nil || got.Used != 800 {
		t.Fatalf("a refused reservation must not write: %+v %v", got, err)
	}
	// Exactly reaching the ceiling is allowed; one token more is not.
	if _, ok, _ := s.Reserve(ctx, "_all", "datatug-demo", 200, 1000, fixedNow); !ok {
		t.Error("used+tokens == limit fits")
	}
	if _, ok, _ := s.Reserve(ctx, "_all", "datatug-demo", 1, 1000, fixedNow); ok {
		t.Error("used+tokens > limit must be refused")
	}
	// A limit of 0 means no ceiling.
	if _, ok, err := s.Reserve(ctx, "free", "datatug-demo", 5_000_000, 0, fixedNow); !ok || err != nil {
		t.Errorf("no ceiling: ok=%v err=%v", ok, err)
	}
	// A negative reservation adds nothing.
	if a, ok, _ := s.Reserve(ctx, "neg", "datatug-demo", -5, 100, fixedNow); !ok || a.Used != 0 {
		t.Errorf("negative reserve: %+v ok=%v", a, ok)
	}
}

func TestStore_Settle_topsUpAndRefunds(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	s := Store{}
	if _, ok, _ := s.Reserve(ctx, "_all", "datatug-demo", 1000, 5000, fixedNow); !ok {
		t.Fatal("reserve")
	}
	if err := s.Settle(ctx, "_all", "datatug-demo", -580, fixedNow); err != nil { // the call really used 420
		t.Fatal(err)
	}
	if a, _ := s.Allowance(ctx, "_all", "datatug-demo", 5000, fixedNow); a.Used != 420 {
		t.Errorf("after a refund: %+v", a)
	}
	if err := s.Settle(ctx, "_all", "datatug-demo", 300, fixedNow); err != nil { // a top-up past the estimate
		t.Fatal(err)
	}
	if a, _ := s.Allowance(ctx, "_all", "datatug-demo", 5000, fixedNow); a.Used != 720 {
		t.Errorf("after a top-up: %+v", a)
	}
	if err := s.Settle(ctx, "_all", "datatug-demo", -100000, fixedNow); err != nil {
		t.Fatal(err)
	}
	if a, _ := s.Allowance(ctx, "_all", "datatug-demo", 5000, fixedNow); a.Used != 0 {
		t.Errorf("usage never goes below zero: %+v", a)
	}
	// Settling a document that does not exist: a refund is a no-op, a top-up creates it.
	if err := s.Settle(ctx, "ghost", "datatug-demo", -5, fixedNow); err != nil {
		t.Fatal(err)
	}
	if a, _ := s.Allowance(ctx, "ghost", "datatug-demo", 5000, fixedNow); a.Used != 0 {
		t.Errorf("ghost refund: %+v", a)
	}
	if err := s.Settle(ctx, "ghost", "datatug-demo", 7, fixedNow); err != nil {
		t.Fatal(err)
	}
	if a, _ := s.Allowance(ctx, "ghost", "datatug-demo", 5000, fixedNow); a.Used != 7 {
		t.Errorf("ghost top-up: %+v", a)
	}
}

// reserveWorker runs the transaction worker that Reserve hands to the backend
// against a scripted transaction, several times if asked (a backend retries the
// worker on contention). It tests the check-and-add logic itself, which the
// in-memory database cannot exercise under contention.
func TestStore_Reserve_workerIsRetrySafeAndFailsClosed(t *testing.T) {
	ctrl := gomock.NewController(t)
	db := mock_dal.NewMockBackend(ctrl)
	db.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	ctx := facade.WithSneatDB(context.Background(), dal.NewDB(db))
	var sets int
	db.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, worker dal.RWTxWorker, _ ...dal.TransactionOption) error {
			// First attempt: the document says 900 used, the reservation of 200 does not
			// fit under 1000, so nothing is written. The backend retries the worker (a
			// contended transaction): the document now says 100, and it fits.
			for _, used := range []int64{900, 100} {
				tx := mock_dal.NewMockReadwriteTransaction(ctrl)
				tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rec record.Record) error {
					rec.Data().(*dbo4aicloud.AllowanceDbo).TokensUsed = used
					rec.SetError(nil)
					return nil
				})
				if used == 100 {
					tx.EXPECT().Set(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rec record.Record) error {
						sets++
						if got := rec.Data().(*dbo4aicloud.AllowanceDbo).TokensUsed; got != 300 {
							t.Errorf("written usage = %d, want 300", got)
						}
						return nil
					})
				}
				if err := worker(ctx, tx); err != nil {
					return err
				}
			}
			return nil
		})
	a, ok, err := Store{}.Reserve(ctx, "_all", "datatug-demo", 200, 1000, fixedNow)
	if err != nil || !ok || a.Used != 300 || sets != 1 {
		t.Fatalf("allowance=%+v ok=%v err=%v sets=%d: the outcome must come from the attempt that committed", a, ok, err, sets)
	}
}

func TestStore_ReserveAndSettle_errors(t *testing.T) {
	wantErr := errors.New("firestore unavailable")
	noDB := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) { return nil, wantErr })
	if _, ok, err := (Store{}).Reserve(noDB, "u", "p", 1, 10, fixedNow); !errors.Is(err, wantErr) || ok {
		t.Errorf("Reserve without a db: ok=%v err=%v", ok, err)
	}
	if err := (Store{}).Settle(noDB, "u", "p", 1, fixedNow); !errors.Is(err, wantErr) {
		t.Errorf("Settle without a db: %v", err)
	}

	for name, call := range map[string]func(ctx context.Context) error{
		"Reserve": func(ctx context.Context) error {
			_, _, err := Store{}.Reserve(ctx, "u", "p", 1, 10, fixedNow)
			return err
		},
		"Settle": func(ctx context.Context) error { return Store{}.Settle(ctx, "u", "p", 1, fixedNow) },
	} {
		t.Run(name+" get error", func(t *testing.T) {
			ctrl := gomock.NewController(t)
			db := mock_dal.NewMockBackend(ctrl)
			db.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
			db.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any()).
				DoAndReturn(func(ctx context.Context, worker dal.RWTxWorker, _ ...dal.TransactionOption) error {
					tx := mock_dal.NewMockReadwriteTransaction(ctrl)
					tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rec record.Record) error {
						rec.SetError(wantErr)
						return wantErr
					})
					return worker(ctx, tx)
				})
			if err := call(facade.WithSneatDB(context.Background(), dal.NewDB(db))); !errors.Is(err, wantErr) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

// The dbo's own rules still apply inside the transaction (the in-memory
// database does not call Validate itself).
func TestStore_ReserveAndSettle_validateTheRecord(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	if _, _, err := (Store{}).Reserve(ctx, "u", " ", 1, 10, fixedNow); err == nil {
		t.Error("Reserve must refuse a record with no product")
	}
	if err := (Store{}).Settle(ctx, "u", " ", 1, fixedNow); err == nil {
		t.Error("Settle must refuse a record with no product")
	}
}

func TestAllowanceRecordPlacement(t *testing.T) {
	rec := newAllowanceRecord("product", "user", "2026-10-26")
	if got := rec.Record.Key().String(); got != "ext/aicloud/allowances/product_user_2026-10-26" {
		t.Fatalf("allowance key = %s", got)
	}
}
