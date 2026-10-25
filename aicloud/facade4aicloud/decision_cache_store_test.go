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
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"go.uber.org/mock/gomock"
)

const cacheKey = "0123456789abcdef"

func cacheEntry() aicloud.DecisionCacheEntry {
	return aicloud.DecisionCacheEntry{
		Product: "datatug-demo", Engine: "jev", Model: "jev-1.13.0", Decision: `{"module":{"value":"m","confidence":1}}`,
		CreatedAt: fixedNow, LastHitAt: fixedNow, ExpiresAt: fixedNow.Add(30 * 24 * time.Hour),
	}
}

func TestNewDecisionCacheStore(t *testing.T) {
	// The constructor returns the Firestore-backed implementation of the interface.
	var _ aicloud.DecisionCacheStore = NewDecisionCacheStore()
}

// The round trip runs on the in-memory database. That database never calls
// Validate(), so the dbo's own rules are tested separately (dbo4aicloud) and the
// rejection of an invalid entry is tested below by observing the error.
func TestDecisionCacheStore_putGetTouch(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	s := NewDecisionCacheStore()

	if _, found, err := s.Get(ctx, cacheKey); err != nil || found {
		t.Fatalf("empty store: found=%v err=%v", found, err)
	}
	if err := s.Put(ctx, cacheKey, cacheEntry()); err != nil {
		t.Fatalf("Put: %v", err)
	}
	got, found, err := s.Get(ctx, cacheKey)
	if err != nil || !found {
		t.Fatalf("Get: found=%v err=%v", found, err)
	}
	want := cacheEntry()
	if got.Product != want.Product || got.Engine != want.Engine || got.Model != want.Model || got.Decision != want.Decision ||
		!got.CreatedAt.Equal(want.CreatedAt) || !got.ExpiresAt.Equal(want.ExpiresAt) || got.HitCount != 0 {
		t.Errorf("round trip: got %+v, want %+v", got, want)
	}

	later := fixedNow.Add(time.Hour)
	if err := s.Touch(ctx, cacheKey, later, later.Add(30*24*time.Hour)); err != nil {
		t.Fatalf("Touch: %v", err)
	}
	if err := s.Touch(ctx, cacheKey, later, later.Add(30*24*time.Hour)); err != nil {
		t.Fatalf("Touch: %v", err)
	}
	got, _, _ = s.Get(ctx, cacheKey)
	if got.HitCount != 2 || !got.LastHitAt.Equal(later) || !got.ExpiresAt.Equal(later.Add(30*24*time.Hour)) {
		t.Errorf("after two touches: %+v", got)
	}
	if !got.CreatedAt.Equal(want.CreatedAt) {
		t.Errorf("a touch must not change CreatedAt: %v", got.CreatedAt)
	}
}

func TestDecisionCacheStore_touchMissingEntryIsNotAnError(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	if err := NewDecisionCacheStore().Touch(ctx, cacheKey, fixedNow, fixedNow.Add(time.Hour)); err != nil {
		t.Fatalf("Touch of a swept entry: %v", err)
	}
	if _, found, _ := NewDecisionCacheStore().Get(ctx, cacheKey); found {
		t.Error("a touch must not create the entry")
	}
}

func TestDecisionCacheStore_putRejectsAnInvalidEntry(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	bad := cacheEntry()
	bad.Decision = ""
	if err := NewDecisionCacheStore().Put(ctx, cacheKey, bad); err == nil {
		t.Fatal("an entry with no decision must not be stored")
	}
	if _, found, _ := NewDecisionCacheStore().Get(ctx, cacheKey); found {
		t.Error("a rejected entry must not be readable")
	}
}

func TestDecisionCacheStore_noDatabase(t *testing.T) {
	wantErr := errors.New("no db")
	ctx := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) { return nil, wantErr })
	s := NewDecisionCacheStore()
	if _, _, err := s.Get(ctx, cacheKey); !errors.Is(err, wantErr) {
		t.Errorf("Get: %v", err)
	}
	if err := s.Put(ctx, cacheKey, cacheEntry()); !errors.Is(err, wantErr) {
		t.Errorf("Put: %v", err)
	}
	if err := s.Touch(ctx, cacheKey, fixedNow, fixedNow); !errors.Is(err, wantErr) {
		t.Errorf("Touch: %v", err)
	}
}

func TestDecisionCacheStore_readErrorsPropagate(t *testing.T) {
	wantErr := errors.New("firestore unavailable")

	t.Run("Get", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		db := mock_dal.NewMockBackend(ctrl)
		db.EXPECT().Adapter().Return(dal.NewAdapter("test", "memory")).AnyTimes()
		db.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rec record.Record) error {
			rec.SetError(wantErr)
			return wantErr
		})
		ctx := facade.WithSneatDB(context.Background(), dal.NewDB(db))
		if _, found, err := NewDecisionCacheStore().Get(ctx, cacheKey); !errors.Is(err, wantErr) || found {
			t.Fatalf("found=%v err=%v", found, err)
		}
	})

	t.Run("Touch", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		db := mock_dal.NewMockBackend(ctrl)
		db.EXPECT().Adapter().Return(dal.NewAdapter("test", "memory")).AnyTimes()
		db.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, worker dal.RWTxWorker, _ ...dal.TransactionOption) error {
				tx := mock_dal.NewMockReadwriteTransaction(ctrl)
				tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rec record.Record) error {
					rec.SetError(wantErr)
					return wantErr
				})
				return worker(ctx, tx)
			})
		ctx := facade.WithSneatDB(context.Background(), dal.NewDB(db))
		if err := NewDecisionCacheStore().Touch(ctx, cacheKey, fixedNow, fixedNow); !errors.Is(err, wantErr) {
			t.Fatalf("err=%v", err)
		}
	})

	// A stored record that breaks the dbo's rules (here a negative hit count, as a
	// corrupted document would) is refused by Touch rather than rewritten.
	t.Run("Touch of a corrupt record", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		db := mock_dal.NewMockBackend(ctrl)
		db.EXPECT().Adapter().Return(dal.NewAdapter("test", "memory")).AnyTimes()
		db.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, worker dal.RWTxWorker, _ ...dal.TransactionOption) error {
				tx := mock_dal.NewMockReadwriteTransaction(ctrl)
				tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rec record.Record) error {
					dbo := rec.Data().(*dbo4aicloud.DecisionCacheDbo)
					*dbo = toDbo(cacheEntry())
					dbo.HitCount = -10
					rec.SetError(nil)
					return nil
				})
				return worker(ctx, tx)
			})
		ctx := facade.WithSneatDB(context.Background(), dal.NewDB(db))
		if err := NewDecisionCacheStore().Touch(ctx, cacheKey, fixedNow, fixedNow.Add(time.Hour)); err == nil {
			t.Fatal("expected the dbo validation error")
		}
	})
}
