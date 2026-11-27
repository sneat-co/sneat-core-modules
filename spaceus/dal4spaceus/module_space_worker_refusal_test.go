package dal4spaceus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// Issue sneat-co/sneat-core-modules#416 (1): a nil, empty or blank user is
// refused before the runner reads anything, whatever the Space.
func TestRunModuleSpaceWorkerWithUserCtx_RefusesAnonymousBeforeAnyRead(t *testing.T) {
	for name, userCtx := range map[string]facade.UserContext{
		"no_user":       nil,
		"empty_user_id": userIDOf(""),
		"blank_user_id": userIDOf("  \t "),
	} {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			backend := mock_dal.NewMockBackend(ctrl)
			// Only Adapter() is expected: any Get, GetMulti or transaction fails the test.
			backend.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
			ctx := facade.NewContextWithUser(facade.WithSneatDB(context.Background(), dal.NewDB(backend)), userCtx)

			err := RunModuleSpaceWorkerWithUserCtx(ctx, "s_refusal", "refusal_mod", new(fooModuleSpaceData),
				func(facade.ContextWithUser, dal.ReadwriteTransaction, *ModuleSpaceWorkerParams[*fooModuleSpaceData]) error {
					t.Fatal("the worker must not run for an anonymous caller")
					return nil
				})

			require.True(t, errors.Is(err, facade.ErrUnauthorized), "got: %v", err)
		})
	}
}

// Issue sneat-co/sneat-core-modules#416 (2): a missing Space answers a
// signed-in caller with the ErrNotSpaceMember refusal itself, exactly as a
// Space the caller is not in does, so the answer does not reveal whether the
// Space exists.
func TestRunModuleSpaceWorkerWithUserCtx_MissingSpaceIsTheNonMemberRefusal(t *testing.T) {
	const spaceID = coretypes.SpaceID("s_missing")
	counting := &preTxCountingDB{DB: sneatcoretesting.NewMemoryDB()}
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), counting), "outsider")

	err := RunModuleSpaceWorkerWithUserCtx(ctx, spaceID, "refusal_mod", new(fooModuleSpaceData),
		func(facade.ContextWithUser, dal.ReadwriteTransaction, *ModuleSpaceWorkerParams[*fooModuleSpaceData]) error {
			t.Fatal("the worker must not run for a missing Space")
			return nil
		})

	require.Equal(t, ErrNotSpaceMember, err)
	require.Equal(t, 1, counting.gets, "one read of the Space, as before: no extra read")
	require.Zero(t, counting.txs, "refused before any transaction")
}

// Only not-found is the refusal: any other read failure is still an error.
func TestRunModuleSpaceWorkerWithUserCtx_SpaceReadFailureIsAnError(t *testing.T) {
	readErr := errors.New("db unavailable")
	ctrl := gomock.NewController(t)
	backend := mock_dal.NewMockBackend(ctrl)
	backend.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	backend.EXPECT().Get(gomock.Any(), gomock.Any()).Return(readErr).Times(1)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), dal.NewDB(backend)), "outsider")

	err := RunModuleSpaceWorkerWithUserCtx(ctx, "s_read_fails", "refusal_mod", new(fooModuleSpaceData),
		func(facade.ContextWithUser, dal.ReadwriteTransaction, *ModuleSpaceWorkerParams[*fooModuleSpaceData]) error {
			t.Fatal("the worker must not run when the Space cannot be read")
			return nil
		})

	require.ErrorIs(t, err, readErr)
	require.NotErrorIs(t, err, ErrNotSpaceMember)
}

// preTxCountingDB counts reads made outside a transaction and transactions
// started.
type preTxCountingDB struct {
	dal.DB
	gets, txs int
}

func (d *preTxCountingDB) Get(ctx context.Context, r dalrecord.Record) error {
	d.gets++
	return d.DB.Get(ctx, r)
}

func (d *preTxCountingDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	d.txs++
	return d.DB.RunReadwriteTransaction(ctx, f, options...)
}
