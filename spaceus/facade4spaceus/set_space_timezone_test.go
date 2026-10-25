package facade4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const (
	testUserID  = "user1"
	testSpaceID = coretypes.SpaceID("space1")
)

func newValidSpaceDbo(userIDs []string) *dbo4spaceus.SpaceDbo {
	now := time.Now()
	dbo := &dbo4spaceus.SpaceDbo{}
	dbo.Type = coretypes.SpaceTypeFamily
	dbo.Status = dbmodels.StatusActive
	dbo.UserIDs = userIDs
	dbo.CreatedBy = userIDs[0]
	dbo.CreatedAt = now
	dbo.UpdatedBy = userIDs[0]
	dbo.UpdatedAt = now
	dbo.Version = 1
	return dbo
}

func setupMockDBForSetSpaceTimezone(
	t *testing.T,
	spaceDbo *dbo4spaceus.SpaceDbo,
) dal.DB {
	t.Helper()
	ctrl := gomock.NewController(t)
	mockDB := mock_dal.NewMockBackend(ctrl)
	mockDB.EXPECT().Adapter().Return(dal.NewAdapter("test", "memory")).AnyTimes()

	mockDB.EXPECT().
		RunReadwriteTransaction(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
			tx := mock_dal.NewMockReadwriteTransaction(ctrl)
			tx.EXPECT().
				GetMulti(gomock.Any(), gomock.Any()).
				DoAndReturn(func(ctx context.Context, records []record.Record) error {
					for _, rec := range records {
						if rec.Key().Collection() == "spaces" {
							rec.SetError(nil)
							*rec.Data().(*dbo4spaceus.SpaceDbo) = *spaceDbo
						}
					}
					return nil
				}).AnyTimes()
			tx.EXPECT().
				Update(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				DoAndReturn(func(ctx context.Context, key *record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
					return nil
				}).AnyTimes()
			return worker(ctx, tx)
		})
	return dal.NewDB(mockDB)
}

func TestSetSpaceTimezone_nil_ctx_panics(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic for nil ctx, but did not panic")
		}
	}()
	loc, _ := time.LoadLocation("Europe/London")
	_, _ = SetSpaceTimezone(nil, testSpaceID, loc)
}

func TestSetSpaceTimezone_nil_loc_panics(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic for nil loc, but did not panic")
		}
	}()
	ctx := facade.NewContextWithUserID(context.Background(), testUserID)
	_, _ = SetSpaceTimezone(ctx, testSpaceID, nil)
}

func TestSetSpaceTimezone_empty_spaceID_returns_error(t *testing.T) {
	ctx := facade.NewContextWithUserID(context.Background(), testUserID)
	loc, err := time.LoadLocation("Europe/London")
	require.NoError(t, err)
	_, err = SetSpaceTimezone(ctx, "", loc)
	assert.Error(t, err)
}

func TestSetSpaceTimezone_member_sets_timezone(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)

	spaceDbo := newValidSpaceDbo([]string{testUserID})
	mockDB := setupMockDBForSetSpaceTimezone(t, spaceDbo)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), dal.NewDB(mockDB)), testUserID)

	space, err := SetSpaceTimezone(ctx, testSpaceID, loc)
	require.NoError(t, err)
	require.NotNil(t, space.Data.Timezone, "expected Timezone to be set")
	assert.Equal(t, "America/New_York", space.Data.Timezone.Iana)
	assert.Equal(t, 0, space.Data.Timezone.OffsetMinutes%15, "OffsetMinutes should be divisible by 15")
}

func TestSetSpaceTimezone_non_member_rejected(t *testing.T) {
	const otherUserID = "other_user"
	loc, err := time.LoadLocation("Europe/Paris")
	require.NoError(t, err)

	// Space that has testUserID as member, not otherUserID
	spaceDbo := newValidSpaceDbo([]string{testUserID})
	ctrl := gomock.NewController(t)
	mockDB := mock_dal.NewMockBackend(ctrl)
	mockDB.EXPECT().Adapter().Return(dal.NewAdapter("test", "memory")).AnyTimes()
	mockDB.EXPECT().
		RunReadwriteTransaction(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
			tx := mock_dal.NewMockReadwriteTransaction(ctrl)
			tx.EXPECT().
				GetMulti(gomock.Any(), gomock.Any()).
				DoAndReturn(func(ctx context.Context, records []record.Record) error {
					for _, rec := range records {
						if rec.Key().Collection() == "spaces" {
							rec.SetError(nil)
							*rec.Data().(*dbo4spaceus.SpaceDbo) = *spaceDbo
						}
					}
					return nil
				}).AnyTimes()
			return worker(ctx, tx)
		})

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), dal.NewDB(mockDB)), otherUserID)
	_, err = SetSpaceTimezone(ctx, testSpaceID, loc)
	assert.Error(t, err)
	assert.True(t, errors.Is(err, facade.ErrUnauthorized), "expected ErrUnauthorized, got: %v", err)
}
