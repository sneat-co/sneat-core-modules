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
