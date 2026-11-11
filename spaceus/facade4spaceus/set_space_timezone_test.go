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
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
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
	mockDB.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()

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
	mockDB.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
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

func TestSetSpaceTimezone_GatedWritePolicy(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := context.Background()
	userID := "usertz1"

	userEntry := dbo4userus.NewUserEntry(userID)
	userEntry.Data.CountryID = "--"
	userEntry.Data.Status = dbmodels.StatusActive
	userEntry.Data.Gender = dbmodels.GenderMale
	userEntry.Data.AgeGroup = dbmodels.AgeGroupAdult
	userEntry.Data.Type = briefs4contactus.ContactTypePerson
	userEntry.Data.Names = &person.NameFields{FirstName: "TZ", LastName: "User"}
	userEntry.Data.Created = dbmodels.CreatedInfo{
		Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
	}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, userEntry.Record)
	}))

	gate := "test.timezone.gate"
	spaceID := coretypes.SpaceID("spacetz1")
	spaceDbo := &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:   coretypes.SpaceTypeTeam,
			Title:  "Gated Timezone Space",
			Status: dbmodels.StatusActive,
		},
		UserIDs:    []string{userID},
		InviteGate: gate,
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
			CreatedByField: with.CreatedByField{CreatedBy: userID},
		},
	}
	spaceDbo.Timezone = &dbmodels.Timezone{Iana: "UTC", OffsetMinutes: 0}
	spaceDbo.IncreaseVersion(time.Now(), userID)
	spaceEntry := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, spaceDbo)
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, spaceEntry.Record)
	}))

	// 1. Process-registered denial overrides caller context allow
	require.NoError(t, contract4spaceus.OptInGateWritePolicy(gate, contract4spaceus.GatedWriteAuthorizerFunc(
		func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			if params.Action == contract4spaceus.WriteActionSetSpaceTimezone {
				return contract4spaceus.ErrGatedWriteDenied
			}
			return nil
		},
	)))

	contextAllowAuth := contract4spaceus.GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
		return nil
	})
	userCtxWithAllow := facade.NewContextWithUserID(
		contract4spaceus.WithGatedWriteAuthorizer(
			contract4spaceus.WithOptedInGate(facade.WithSneatDB(ctx, db), gate, contextAllowAuth),
			contextAllowAuth,
		),
		userID,
	)

	parisLoc, err := time.LoadLocation("Europe/Paris")
	require.NoError(t, err)

	_, err = SetSpaceTimezone(userCtxWithAllow, spaceID, parisLoc)
	require.Error(t, err)
	assert.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied, "process registered denial must win against context allow")

	// Verify Space timezone remains unchanged in DB
	reloadedSpace := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(ctx, reloadedSpace.Record))
	assert.Equal(t, "UTC", reloadedSpace.Data.Timezone.Iana, "timezone in DB must remain unchanged after denial")

	// 2. Authorized write succeeds
	allowedGate := "test.timezone.allowed"
	allowedSpaceID := coretypes.SpaceID("spacetz2")
	allowedSpaceDbo := &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:   coretypes.SpaceTypeTeam,
			Title:  "Allowed Timezone Space",
			Status: dbmodels.StatusActive,
		},
		UserIDs:    []string{userID},
		InviteGate: allowedGate,
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
			CreatedByField: with.CreatedByField{CreatedBy: userID},
		},
	}
	allowedSpaceDbo.Timezone = &dbmodels.Timezone{Iana: "UTC", OffsetMinutes: 0}
	allowedSpaceDbo.IncreaseVersion(time.Now(), userID)
	allowedSpaceEntry := dbo4spaceus.NewSpaceEntryWithDbo(allowedSpaceID, allowedSpaceDbo)
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, allowedSpaceEntry.Record)
	}))

	require.NoError(t, contract4spaceus.OptInGateWritePolicy(allowedGate, contract4spaceus.GatedWriteAuthorizerFunc(
		func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			return nil
		},
	)))
	userCtxAllowed := facade.NewContextWithUserID(facade.WithSneatDB(ctx, db), userID)
	_, err = SetSpaceTimezone(userCtxAllowed, allowedSpaceID, parisLoc)
	require.NoError(t, err)

	require.NoError(t, db.Get(ctx, allowedSpaceEntry.Record))
	assert.Equal(t, "Europe/Paris", allowedSpaceEntry.Data.Timezone.Iana)

	// 3. Legacy ungated space succeeds
	legacySpaceID := coretypes.SpaceID("spacetzlegacy")
	legacySpaceDbo := &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:   coretypes.SpaceTypeTeam,
			Title:  "Legacy Timezone Space",
			Status: dbmodels.StatusActive,
		},
		UserIDs: []string{userID},
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
			CreatedByField: with.CreatedByField{CreatedBy: userID},
		},
	}
	legacySpaceDbo.Timezone = &dbmodels.Timezone{Iana: "UTC", OffsetMinutes: 0}
	legacySpaceDbo.IncreaseVersion(time.Now(), userID)
	legacySpaceEntry := dbo4spaceus.NewSpaceEntryWithDbo(legacySpaceID, legacySpaceDbo)
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, legacySpaceEntry.Record)
	}))

	_, err = SetSpaceTimezone(userCtxAllowed, legacySpaceID, parisLoc)
	require.NoError(t, err)
	require.NoError(t, db.Get(ctx, legacySpaceEntry.Record))
	assert.Equal(t, "Europe/Paris", legacySpaceEntry.Data.Timezone.Iana)
}
