package dal4spaceus

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/monitoring"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestSpaceWorkerParams_GetRecords(t *testing.T) {
	type args struct {
		records []record.Record
	}
	const userID = "user1"
	const spaceID = "space1"

	tests := []struct {
		name    string
		params  SpaceWorkerParams
		args    args
		wantErr assert.ErrorAssertionFunc
	}{
		{
			name: "no user context - space record transactionally loaded",
			params: SpaceWorkerParams{
				Space:   dbo4spaceus.NewSpaceEntry(spaceID),
				UserCtx: nil,
			},
			wantErr: func(t assert.TestingT, err error, i ...any) bool {
				return assert.NoError(t, err, i...)
			},
		},
		{
			name: "with user context - space record transactionally loaded",
			params: SpaceWorkerParams{
				Space:   dbo4spaceus.NewSpaceEntry(spaceID),
				UserCtx: facade.NewUserContext(userID),
			},
			wantErr: func(t assert.TestingT, err error, i ...any) bool {
				return assert.NoError(t, err, i...)
			},
		},
	}

	ctx := context.Background()

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockController := gomock.NewController(t)
			tx := mock_dal.NewMockReadTransaction(mockController)

			// Assert that GetMulti is called with the records
			tx.EXPECT().
				GetMulti(ctx, gomock.Any()).
				Times(1).
				Do(func(ctx context.Context, records []record.Record) error {
					assert.Equal(t, 1, len(records))
					for i := range records {
						records[i].SetError(nil)
					}
					if tt.params.Space.Data != nil {
						tt.params.Space.Data.Type = coretypes.SpaceTypeGroup
						tt.params.Space.Data.Status = dbmodels.StatusActive
						tt.params.Space.Data.UserIDs = []string{userID}
						tt.params.Space.Data.CreatedBy = userID
						tt.params.Space.Data.CreatedAt = time.Now()
						tt.params.Space.Data.UpdatedBy = tt.params.Space.Data.CreatedBy
						tt.params.Space.Data.UpdatedAt = tt.params.Space.Data.CreatedAt
						tt.params.Space.Data.Version = 1
					}
					return nil
				})

			tt.wantErr(t,
				tt.params.GetRecords(ctx, tx, tt.args.records...),
				fmt.Sprintf("GetRecords(ctx, tx, %+v)", tt.args.records))
		})
	}
}

// TestSpaceWorkerParams_GetRecords_SpaceAccessAuthorizedByCaller_SkipsMembershipGate
// pins the sneat-core-modules half of the facade.SpaceAccessAuthorizedByCaller
// contract: this package's membership gate must not run for a context created
// by that helper. The space here deliberately has a member list that does NOT
// (and, since the caller's ID is "", cannot) include the caller -- the read
// must still succeed, because the helper's contract is "the membership gate
// will not run for this transaction", not "it happens to have permission".
//
// This is the production call site: invitus/facade4invitus/claim_personal_invite.go
// uses facade.SpaceAccessAuthorizedByCaller for exactly this reason -- an
// invitee is not yet a space member when their invite is claimed.
func TestSpaceWorkerParams_GetRecords_SpaceAccessAuthorizedByCaller_SkipsMembershipGate(t *testing.T) {
	const spaceID = "space1"
	const existingMember = "user-who-is-not-the-caller"

	ctx := context.Background()
	mockController := gomock.NewController(t)
	tx := mock_dal.NewMockReadTransaction(mockController)

	params := SpaceWorkerParams{
		Space:   dbo4spaceus.NewSpaceEntry(spaceID),
		UserCtx: facade.SpaceAccessAuthorizedByCaller(ctx).User(),
	}

	require.Equal(t, "", params.UserID(), "sanity check: SpaceAccessAuthorizedByCaller's user ID must be empty")

	tx.EXPECT().
		GetMulti(ctx, gomock.Any()).
		Times(1).
		Do(func(_ context.Context, records []record.Record) error {
			for i := range records {
				records[i].SetError(nil)
			}
			params.Space.Data.Type = coretypes.SpaceTypeGroup
			params.Space.Data.Status = dbmodels.StatusActive
			params.Space.Data.UserIDs = []string{existingMember}
			params.Space.Data.CreatedBy = existingMember
			params.Space.Data.CreatedAt = time.Now()
			params.Space.Data.UpdatedBy = existingMember
			params.Space.Data.UpdatedAt = params.Space.Data.CreatedAt
			params.Space.Data.Version = 1
			return nil
		})

	err := params.GetRecords(ctx, tx)

	assert.NoError(t, err, "facade.SpaceAccessAuthorizedByCaller's context must bypass the space-membership gate")
}

// TestSpaceWorkerParams_GetRecords_InvalidPersistedRecord_ReportsInsteadOfFailing
// is a regression test for the set_user_country 500: a legacy space record
// that is already in the DB (type "private" with an empty title, invalid per
// SpaceBrief.Validate()) must still load successfully on READ. The validation
// failure is reported to monitoring rather than turned into a hard error,
// because refusing to read an already-persisted record does not fix the data
// — it only breaks unrelated features built on top of the read.
func TestSpaceWorkerParams_GetRecords_InvalidPersistedRecord_ReportsInsteadOfFailing(t *testing.T) {
	const spaceID = "ao58m" // shape of a real legacy space ID, per the production incident

	var (
		captureCount int
		capturedErr  error
	)
	monitoring.SetErrorCapturer(func(_ context.Context, err error) monitoring.Event {
		captureCount++
		capturedErr = err
		return monitoring.Event{}
	})
	t.Cleanup(func() {
		// Leave the process-global capturer in a harmless state for any test
		// that runs after this one in the same binary.
		monitoring.SetErrorCapturer(func(_ context.Context, _ error) monitoring.Event {
			return monitoring.Event{}
		})
	})

	ctx := context.Background()
	mockController := gomock.NewController(t)
	tx := mock_dal.NewMockReadTransaction(mockController)

	params := SpaceWorkerParams{
		Space: dbo4spaceus.NewSpaceEntry(spaceID),
	}

	tx.EXPECT().
		GetMulti(ctx, gomock.Any()).
		Times(1).
		Do(func(_ context.Context, records []record.Record) error {
			for i := range records {
				records[i].SetError(nil)
			}
			// A genuinely invalid persisted record: an unrecognised space type.
			//
			// This deliberately does NOT use the legacy "private" value that
			// motivated the original incident. PR #170 taught SpaceBrief.Validate()
			// to canonicalize "private" -> "personal", so such a record is now
			// VALID on read and no longer exercises this path at all — which is
			// exactly why this test failed once #170 landed. The read-tolerance
			// asserted here must outlive any single legacy value, so the fixture
			// uses a type that is invalid outright.
			params.Space.Data.Type = "no-such-space-type"
			params.Space.Data.Title = ""
			params.Space.Data.Status = dbmodels.StatusActive
			params.Space.Data.UserIDs = []string{"user1"}
			params.Space.Data.CreatedBy = "user1"
			params.Space.Data.CreatedAt = time.Now()
			params.Space.Data.UpdatedBy = "user1"
			params.Space.Data.UpdatedAt = time.Now()
			params.Space.Data.Version = 1
			return nil
		})

	err := params.GetRecords(ctx, tx)

	assert.NoError(t, err, "reading an already-persisted invalid space record must not fail the read")
	if assert.Equal(t, 1, captureCount, "the invalid persisted record should be reported to monitoring exactly once") {
		if assert.Error(t, capturedErr) {
			assert.Contains(t, capturedErr.Error(), "space record loaded from DB is not valid")
		}
	}
}

// TestApplySpaceUpdates_InvalidSpaceData_StillFailsWrite is a regression test
// proving that write-path validation was NOT weakened by the read-path fix
// above: attempting to persist a new/updated space record that fails
// SpaceBrief.Validate() must still hard-fail, with no calls made to the
// underlying transaction.
func TestApplySpaceUpdates_InvalidSpaceData_StillFailsWrite(t *testing.T) {
	ctx := context.Background()
	mockController := gomock.NewController(t)
	// No EXPECT() calls are set up: applySpaceUpdates must fail validation
	// before it ever touches the transaction (Insert/Set/Update).
	tx := mock_dal.NewMockReadwriteTransaction(mockController)

	params := &SpaceWorkerParams{
		Space: dbo4spaceus.NewSpaceEntry("space1"),
	}
	params.Space.Data.Type = "private"
	params.Space.Data.Title = ""
	params.Space.Data.Status = dbmodels.StatusActive
	params.Space.Record.MarkAsChanged()

	err := applySpaceUpdates(ctx, tx, params)

	if assert.Error(t, err, "writing an invalid space record must still fail") {
		assert.Contains(t, err.Error(), "space record is not valid before applying")
	}
}
