package dal4spaceus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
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

// The #416 refusal must not catch facade.SpaceAccessAuthorizedByCaller: an
// invite claim runs under it after checking the invite's ID + PIN, so the
// invitee, not yet a member, still reaches the worker (the regression that
// broke accept_personal_invite with 401 in sneat-go).
func TestRunModuleSpaceWorkerWithUserCtx_CallerAuthorizedOptOutRunsTheWorker(t *testing.T) {
	const spaceID = coretypes.SpaceID("s_invite")
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, spaceID, coretypes.SpaceTypeFamily, []string{"member1"})
	ctx := facade.SpaceAccessAuthorizedByCaller(facade.WithSneatDB(context.Background(), db))

	var ran bool
	err := RunModuleSpaceWorkerWithUserCtx(ctx, spaceID, "refusal_mod", new(fooModuleSpaceData),
		func(facade.ContextWithUser, dal.ReadwriteTransaction, *ModuleSpaceWorkerParams[*fooModuleSpaceData]) error {
			ran = true
			return nil
		})

	require.NoError(t, err)
	require.True(t, ran, "the caller-authorised worker must run")
}

// The opt-out keeps the pre-#416 system-space rule: a system Space still
// needs an authenticated user.
func TestRunModuleSpaceWorkerWithUserCtx_CallerAuthorizedOptOutStillRefusedOnSystemSpace(t *testing.T) {
	const spaceID = coretypes.SpaceID("s_system")
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, spaceID, coretypes.SpaceTypeSystem, nil)
	ctx := facade.SpaceAccessAuthorizedByCaller(facade.WithSneatDB(context.Background(), db))

	err := RunModuleSpaceWorkerWithUserCtx(ctx, spaceID, "refusal_mod", new(fooModuleSpaceData),
		func(facade.ContextWithUser, dal.ReadwriteTransaction, *ModuleSpaceWorkerParams[*fooModuleSpaceData]) error {
			t.Fatal("the worker must not run on a system Space without a user")
			return nil
		})

	require.ErrorIs(t, err, facade.ErrUnauthorized)
	// The system-space rule, not the #416 anonymous refusal (which would
	// answer before reading the Space).
	require.ErrorContains(t, err, "system space")
}

// A Space that does not exist refuses the opt-out too: authorizeSpaceAccess
// skips the membership rule for an empty user ID, so without this the worker
// would run and commit against a missing Space.
func TestRunModuleSpaceWorkerWithUserCtx_CallerAuthorizedOptOutRefusedOnMissingSpace(t *testing.T) {
	counting := &preTxCountingDB{DB: sneatcoretesting.NewMemoryDB()}
	ctx := facade.SpaceAccessAuthorizedByCaller(facade.WithSneatDB(context.Background(), counting))

	err := RunModuleSpaceWorkerWithUserCtx(ctx, "s_missing", "refusal_mod", new(fooModuleSpaceData),
		func(facade.ContextWithUser, dal.ReadwriteTransaction, *ModuleSpaceWorkerParams[*fooModuleSpaceData]) error {
			t.Fatal("the worker must not run for a missing Space")
			return nil
		})

	require.Equal(t, ErrNotSpaceMember, err)
	require.Equal(t, 1, counting.gets)
	require.Zero(t, counting.txs, "refused before any transaction")
}

// Only the opt-out itself is exempt: a user context wrapping it is an
// ordinary blank user and gets the #416 refusal before any read.
func TestRunModuleSpaceWorkerWithUserCtx_WrappedOptOutIsRefused(t *testing.T) {
	counting := &preTxCountingDB{DB: sneatcoretesting.NewMemoryDB()}
	optOut := facade.SpaceAccessAuthorizedByCaller(context.Background()).User()
	ctx := facade.NewContextWithUser(facade.WithSneatDB(context.Background(), counting), wrappedUser{optOut})

	err := RunModuleSpaceWorkerWithUserCtx(ctx, "s_any", "refusal_mod", new(fooModuleSpaceData),
		func(facade.ContextWithUser, dal.ReadwriteTransaction, *ModuleSpaceWorkerParams[*fooModuleSpaceData]) error {
			t.Fatal("the worker must not run for a wrapped opt-out")
			return nil
		})

	require.ErrorIs(t, err, facade.ErrUnauthorized)
	require.Zero(t, counting.gets, "refused before any read")
}

type wrappedUser struct{ facade.UserContext }

// mutateAfterFirstGetDB runs mutate once, right after the pre-transaction
// read: the Space changes between the early check and the transaction.
type mutateAfterFirstGetDB struct {
	dal.DB
	mutate func(ctx context.Context, db dal.DB) error
	done   bool
}

func (d *mutateAfterFirstGetDB) Get(ctx context.Context, r dalrecord.Record) error {
	err := d.DB.Get(ctx, r)
	if !d.done {
		d.done = true
		if mErr := d.mutate(ctx, d.DB); mErr != nil {
			return mErr
		}
	}
	return err
}

// The early checks run on a pre-transaction read and the transaction repeats
// them on its own read, so a member removed, or a Space deleted or (for the
// caller-authorised opt-out) turned into a system Space, after the early check
// never reaches the worker.
func TestRunModuleSpaceWorkerWithUserCtx_TransactionRechecksTheSpace(t *testing.T) {
	const spaceID = coretypes.SpaceID("s_changes")
	deleteSpace := func(ctx context.Context, db dal.DB) error {
		return db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Delete(ctx, dbo4spaceus.NewSpaceEntry(spaceID).Key)
		})
	}
	makeSystem := func(ctx context.Context, db dal.DB) error {
		return db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Update(ctx, dbo4spaceus.NewSpaceEntry(spaceID).Key, []update.Update{update.ByFieldName("type", string(coretypes.SpaceTypeSystem))})
		})
	}
	removeMember := func(ctx context.Context, db dal.DB) error {
		return db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Update(ctx, dbo4spaceus.NewSpaceEntry(spaceID).Key, []update.Update{update.ByFieldName("userIDs", []string{"member2"})})
		})
	}
	member := func(ctx context.Context) facade.ContextWithUser { return facade.NewContextWithUserID(ctx, "member1") }
	for name, tc := range map[string]struct {
		user    func(ctx context.Context) facade.ContextWithUser
		mutate  func(ctx context.Context, db dal.DB) error
		wantErr error
	}{
		"opt_out_space_deleted":       {facade.SpaceAccessAuthorizedByCaller, deleteSpace, ErrNotSpaceMember},
		"opt_out_space_became_system": {facade.SpaceAccessAuthorizedByCaller, makeSystem, facade.ErrUnauthorized},
		"member_removed":              {member, removeMember, ErrNotSpaceMember},
		"member_space_deleted":        {member, deleteSpace, ErrNotSpaceMember},
	} {
		t.Run(name, func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			seedAuthzTestSpace(t, db, spaceID, coretypes.SpaceTypeFamily, []string{"member1", "member2"})
			ctx := tc.user(facade.WithSneatDB(context.Background(), &mutateAfterFirstGetDB{DB: db, mutate: tc.mutate}))

			err := RunModuleSpaceWorkerWithUserCtx(ctx, spaceID, "refusal_mod", new(fooModuleSpaceData),
				func(facade.ContextWithUser, dal.ReadwriteTransaction, *ModuleSpaceWorkerParams[*fooModuleSpaceData]) error {
					t.Fatal("the worker must not run once the Space changed")
					return nil
				})

			require.ErrorIs(t, err, tc.wantErr)
		})
	}
}

// Membership is checked on every attempt, not once per call: a member removed
// by the very write that makes the first attempt lose its conflict is refused
// by the retry.
func TestRunModuleSpaceWorkerWithUserCtx_RetryRefusesAMemberRemovedMeanwhile(t *testing.T) {
	const spaceID = coretypes.SpaceID("s_retry_removed")
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, spaceID, coretypes.SpaceTypeFamily, []string{"member1", "member2"})
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "member1")

	attempts := 0
	err := RunModuleSpaceWorkerWithUserCtx(ctx, spaceID, "refusal_mod", new(fooModuleSpaceData),
		func(_ facade.ContextWithUser, _ dal.ReadwriteTransaction, params *ModuleSpaceWorkerParams[*fooModuleSpaceData]) error {
			if attempts++; attempts == 1 {
				// A separate transaction, so not started from the worker's context.
				require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					return tx.Update(ctx, params.Space.Key, []update.Update{update.ByFieldName("userIDs", []string{"member2"})})
				}))
			}
			params.SpaceModuleEntry.Record.MarkAsChanged()
			return nil
		})

	require.ErrorIs(t, err, ErrNotSpaceMember)
	require.Equal(t, 1, attempts, "the retry must be refused before the worker runs again")
	module := dbo4spaceus.NewSpaceModuleEntry(spaceID, "refusal_mod", new(fooModuleSpaceData))
	require.True(t, dalrecord.IsNotFound(db.Get(context.Background(), module.Record)), "nothing may be written")
}
