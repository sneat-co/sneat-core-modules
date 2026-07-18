package facade4aigateway

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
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
	prev := facade.GetSneatDB
	t.Cleanup(func() { facade.GetSneatDB = prev })
	facade.GetSneatDB = func(context.Context) (dal.DB, error) {
		t.Fatal("GetSneatDB must not be called for an invalid record")
		return nil, nil
	}
	bad := validUsage()
	bad.Product = ""
	if err := RecordUsage(context.Background(), bad); err == nil {
		t.Fatal("expected validation error")
	}
}

func TestRecordUsage_dbError(t *testing.T) {
	prev := facade.GetSneatDB
	t.Cleanup(func() { facade.GetSneatDB = prev })
	wantErr := errors.New("no db")
	facade.GetSneatDB = func(context.Context) (dal.DB, error) { return nil, wantErr }
	if err := RecordUsage(context.Background(), validUsage()); !errors.Is(err, wantErr) {
		t.Fatalf("got %v, want %v", err, wantErr)
	}
}

func TestRecordUsage_insertsRecord(t *testing.T) {
	ctrl := gomock.NewController(t)
	prev := facade.GetSneatDB
	t.Cleanup(func() { facade.GetSneatDB = prev })

	db := mock_dal.NewMockDB(ctrl)
	facade.GetSneatDB = func(context.Context) (dal.DB, error) { return db, nil }

	db.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, worker dal.RWTxWorker, _ ...dal.TransactionOption) error {
			tx := mock_dal.NewMockReadwriteTransaction(ctrl)
			tx.EXPECT().Insert(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			return worker(ctx, tx)
		})

	if err := RecordUsage(context.Background(), validUsage()); err != nil {
		t.Fatalf("RecordUsage: %v", err)
	}
}
