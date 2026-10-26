package facade4aigateway

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aigateway/dbo4aigateway"
	"github.com/sneat-co/sneat-go-core/facade"
	"go.uber.org/mock/gomock"
)

func validUsage() *dbo4aigateway.UsageDbo {
	return &dbo4aigateway.UsageDbo{
		Product:      "sourcer",
		UserID:       "u1",
		Model:        "claude-haiku-4-5",
		InputTokens:  100,
		OutputTokens: 20,
		CostMicroUSD: 200,
		At:           time.Unix(1_700_000_000, 0),
	}
}

func TestRecordUsage_invalidRecord(t *testing.T) {
	// A record failing Validate never touches the DB.
	ctx := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) {
		t.Fatal("GetSneatDB must not be called for an invalid record")
		return nil, nil
	})
	bad := validUsage()
	bad.Product = ""
	if err := RecordUsage(ctx, bad); err == nil {
		t.Fatal("expected validation error")
	}
}

func TestRecordUsage_dbError(t *testing.T) {
	wantErr := errors.New("no db")
	ctx := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) { return nil, wantErr })
	if err := RecordUsage(ctx, validUsage()); !errors.Is(err, wantErr) {
		t.Fatalf("got %v, want %v", err, wantErr)
	}
}

func TestRecordUsage_insertsRecord(t *testing.T) {
	ctrl := gomock.NewController(t)

	db := mock_dal.NewMockBackend(ctrl)

	db.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	ctx := facade.WithSneatDB(context.Background(), dal.NewDB(db))

	db.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, worker dal.RWTxWorker, _ ...dal.TransactionOption) error {
			tx := mock_dal.NewMockReadwriteTransaction(ctrl)
			tx.EXPECT().Insert(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rec record.Record, _ ...dal.InsertOption) error {
				if got := rec.Key().Collection(); got != "usage" {
					t.Fatalf("collection=%s", got)
				}
				if got := rec.Key().Parent().String(); got != "ext/aigateway" {
					t.Fatalf("parent=%s", got)
				}
				return nil
			})
			return worker(ctx, tx)
		})

	if err := RecordUsage(ctx, validUsage()); err != nil {
		t.Fatalf("RecordUsage: %v", err)
	}
}
