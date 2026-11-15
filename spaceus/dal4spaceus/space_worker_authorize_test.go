package dal4spaceus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// runAuthorizeSpaceAccess builds the params INSIDE the transaction callback,
// the way RunSpaceWorkerTx does in production, so a retried attempt can never
// inherit the previous attempt's spaceRecordLoaded flag (issue #202).
func runAuthorizeSpaceAccess(t *testing.T, db dal.DB, spaceID coretypes.SpaceID, userID string) (params *SpaceWorkerParams, err error) {
	t.Helper()
	err = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		params = NewSpaceWorkerParams(facade.NewUserContext(userID), spaceID)
		return params.AuthorizeSpaceAccess(ctx, tx)
	})
	return params, err
}

func TestSpaceWorkerParams_AuthorizeSpaceAccess(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, "s_member_check", coretypes.SpaceTypeFamily, []string{"member"})

	t.Run("member_is_allowed_and_space_is_loaded_once", func(t *testing.T) {
		params, err := runAuthorizeSpaceAccess(t, db, "s_member_check", "member")
		require.NoError(t, err)
		require.True(t, params.spaceRecordLoaded)
		require.Equal(t, []string{"member"}, params.Space.Data.UserIDs)
	})

	t.Run("non_member_and_missing_space_get_one_answer", func(t *testing.T) {
		_, errExisting := runAuthorizeSpaceAccess(t, db, "s_member_check", "outsider")
		_, errMissing := runAuthorizeSpaceAccess(t, db, "s_no_such_space", "outsider")
		require.True(t, errors.Is(errExisting, facade.ErrUnauthorized), "got: %v", errExisting)
		require.True(t, errors.Is(errMissing, facade.ErrUnauthorized), "got: %v", errMissing)
		require.Equal(t, errExisting.Error(), errMissing.Error())
	})

	t.Run("load_failure_is_returned", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		loadErr := errors.New("load failed")
		tx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(loadErr)
		params := NewSpaceWorkerParams(facade.NewUserContext("member"), "s_member_check")
		err := params.AuthorizeSpaceAccess(context.Background(), tx)
		require.ErrorIs(t, err, loadErr)
		require.False(t, errors.Is(err, facade.ErrUnauthorized))
	})
}

// The rule must hold for every ordinary Space type: a check skipped for team
// or club Spaces must fail this test.
func TestSpaceWorkerParams_AuthorizeSpaceAccess_EverySpaceType(t *testing.T) {
	for _, spaceType := range []coretypes.SpaceType{
		coretypes.SpaceTypeFamily, coretypes.SpaceTypeTeam, coretypes.SpaceTypeClub,
	} {
		t.Run(string(spaceType), func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			spaceID := coretypes.SpaceID("s_" + string(spaceType))
			seedAuthzTestSpace(t, db, spaceID, spaceType, []string{"member"})

			_, err := runAuthorizeSpaceAccess(t, db, spaceID, "member")
			require.NoError(t, err, "member")

			_, err = runAuthorizeSpaceAccess(t, db, spaceID, "outsider")
			require.True(t, errors.Is(err, facade.ErrUnauthorized), "non-member: got: %v", err)
		})
	}
}

// emptyUserID is a user context whose ID is empty; facade.NewUserContext
// refuses to build one, but a caller can still hand one in.
type emptyUserID struct{}

func (emptyUserID) GetUserID() string { return "" }

// B2: an empty or absent user is refused before any read, whatever the Space.
func TestSpaceWorkerParams_AuthorizeSpaceAccess_RefusesAnonymousBeforeAnyRead(t *testing.T) {
	for name, userCtx := range map[string]facade.UserContext{
		"empty_user_id": emptyUserID{},
		"no_user":       nil,
	} {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			tx := mock_dal.NewMockReadwriteTransaction(ctrl) // no expectations: any read fails the test
			params := NewSpaceWorkerParams(userCtx, "s_member_check")
			err := params.AuthorizeSpaceAccess(context.Background(), tx)
			require.True(t, errors.Is(err, facade.ErrUnauthorized), "got: %v", err)
			require.False(t, params.spaceRecordLoaded)
		})
	}
}

// M5(2): a retried attempt re-reads the Space, so a member evicted between
// attempts is refused on the retry.
func TestSpaceWorkerParams_AuthorizeSpaceAccess_RetryAfterEvictionIsRefused(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, "s_evict", coretypes.SpaceTypeFamily, []string{"member", "other"})

	_, err := runAuthorizeSpaceAccess(t, db, "s_evict", "member")
	require.NoError(t, err, "first attempt: still a member")

	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(ctx, dbo4spaceus.NewSpaceKey("s_evict"), []update.Update{update.ByFieldName("userIDs", []string{"other"})})
	}))

	_, err = runAuthorizeSpaceAccess(t, db, "s_evict", "member")
	require.True(t, errors.Is(err, facade.ErrUnauthorized), "retry after eviction must be refused, got: %v", err)
}
