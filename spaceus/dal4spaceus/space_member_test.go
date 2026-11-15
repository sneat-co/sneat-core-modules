package dal4spaceus

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func runRequireSpaceMember(t *testing.T, db dal.DB, spaceID coretypes.SpaceID, userID string) (params *SpaceWorkerParams, err error) {
	t.Helper()
	err = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		params = NewSpaceWorkerParams(facade.NewUserContext(userID), spaceID)
		return params.RequireSpaceMember(ctx, tx)
	})
	return params, err
}

// The point of RequireSpaceMember: unlike AuthorizeSpaceAccess it does NOT
// admit a non-member to a system Space.
func TestSpaceWorkerParams_RequireSpaceMember(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, "s_sys", coretypes.SpaceTypeSystem, []string{"member"})
	seedAuthzTestSpace(t, db, "s_family", coretypes.SpaceTypeFamily, []string{"member"})

	for _, spaceID := range []coretypes.SpaceID{"s_sys", "s_family"} {
		t.Run(string(spaceID)+"/member_is_allowed_and_space_is_loaded_once", func(t *testing.T) {
			params, err := runRequireSpaceMember(t, db, spaceID, "member")
			require.NoError(t, err)
			require.True(t, params.spaceRecordLoaded)
		})
		t.Run(string(spaceID)+"/non_member_is_refused", func(t *testing.T) {
			_, err := runRequireSpaceMember(t, db, spaceID, "outsider")
			require.Equal(t, ErrNotSpaceMember, err)
		})
	}

	t.Run("system_space_differs_from_AuthorizeSpaceAccess", func(t *testing.T) {
		_, err := runAuthorizeSpaceAccess(t, db, "s_sys", "outsider")
		require.NoError(t, err, "AuthorizeSpaceAccess keeps admitting any signed-in user to a system Space")
	})

	t.Run("missing_space_gets_the_same_answer", func(t *testing.T) {
		_, err := runRequireSpaceMember(t, db, "s_no_such_space", "outsider")
		require.Equal(t, ErrNotSpaceMember, err)
	})

	t.Run("refusal_text_matches_authorizeSpaceAccess", func(t *testing.T) {
		_, err := runAuthorizeSpaceAccess(t, db, "s_family", "outsider")
		require.Equal(t, err.Error(), ErrNotSpaceMember.Error())
	})

	t.Run("anonymous_is_refused_before_any_read", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(ctrl) // no expectations: any read fails the test
		params := NewSpaceWorkerParams(emptyUserID{}, "s_sys")
		err := params.RequireSpaceMember(context.Background(), tx)
		require.True(t, errors.Is(err, facade.ErrUnauthorized), "got: %v", err)
		require.NotEqual(t, ErrNotSpaceMember, err)
	})

	t.Run("load_failure_is_returned", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		loadErr := errors.New("load failed")
		tx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(loadErr)
		params := NewSpaceWorkerParams(facade.NewUserContext("member"), "s_sys")
		err := params.RequireSpaceMember(context.Background(), tx)
		require.ErrorIs(t, err, loadErr)
		require.False(t, errors.Is(err, facade.ErrUnauthorized))
	})
}

func TestAsSpaceMemberRefusal(t *testing.T) {
	require.Nil(t, AsSpaceMemberRefusal(nil))
	other := errors.New("other")
	require.Equal(t, other, AsSpaceMemberRefusal(other))
	wrapped := fmt.Errorf("failed to execute space worker: %w", ErrNotSpaceMember)
	require.Equal(t, ErrNotSpaceMember, AsSpaceMemberRefusal(wrapped))
}

func TestRunSpaceMemberWorker(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, "s_sys_run", coretypes.SpaceTypeSystem, []string{"member"})
	run := func(userID string) (ran bool, err error) {
		ctx := facade.NewContextWithUser(facade.WithSneatDB(context.Background(), db), facade.NewUserContext(userID))
		err = RunSpaceMemberWorker(ctx, "s_sys_run", func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *SpaceWorkerParams) error {
			ran = true
			return nil
		})
		return ran, err
	}

	ran, err := run("outsider")
	require.Equal(t, ErrNotSpaceMember, err, "refusal comes back unwrapped")
	require.False(t, ran, "the worker must not run for a non-member")

	ran, err = run("member")
	require.NoError(t, err)
	require.True(t, ran)
}
