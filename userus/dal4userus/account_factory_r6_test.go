package dal4userus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

func TestHistoryR6AccountFactoryFailurePrecedesWorkerAndWrites(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "r6_new_user")
	failure := errors.New("r6 account identity unavailable")
	called := false
	err := db.RunReadwriteTransaction(ctx, func(_ context.Context, tx dal.ReadwriteTransaction) error {
		return runUserWorkerTxWithAccountFactory(ctx, tx, ctx.User(), false, func(facade.ContextWithUser, dal.ReadwriteTransaction, *UserWorkerParams) error {
			called = true
			return nil
		}, func() (string, error) { return "", failure })
	})
	require.ErrorIs(t, err, failure)
	require.False(t, called)
	exists, err := db.Exists(ctx, dbo4userus.NewUserKey("r6_new_user"))
	require.NoError(t, err)
	require.False(t, exists)
	newContext := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "r6_created_success")
	const mintedID = "abcdef0123456789abcdef0123456789"
	mintCalls := 0
	require.NoError(t, db.RunReadwriteTransaction(newContext, func(_ context.Context, tx dal.ReadwriteTransaction) error {
		return runUserWorkerTxWithAccountFactory(newContext, tx, newContext.User(), false, func(_ facade.ContextWithUser, _ dal.ReadwriteTransaction, params *UserWorkerParams) error {
			valid := createValidUserEntry("r6_created_success")
			*params.User.Data = *valid.Data
			params.User.Data.AccountContinuityID = "" // A legacy initializer may omit the new field.
			params.User.Record.MarkAsChanged()
			return nil
		}, func() (string, error) { mintCalls++; return mintedID, nil })
	}))
	require.Equal(t, 1, mintCalls)
	created := dbo4userus.NewUserEntry("r6_created_success")
	require.NoError(t, db.Get(newContext, created.Record))
	require.Equal(t, mintedID, created.Data.AccountContinuityID)
	user := createValidUserEntry("r6_existing_user")
	user.Data.AccountContinuityID = "0123456789abcdef0123456789abcdef"
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Insert(ctx, user.Record) }))
	existing := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), user.ID)
	minted := false
	require.NoError(t, db.RunReadwriteTransaction(existing, func(_ context.Context, tx dal.ReadwriteTransaction) error {
		return runUserWorkerTxWithAccountFactory(existing, tx, existing.User(), true, func(_ facade.ContextWithUser, _ dal.ReadwriteTransaction, p *UserWorkerParams) error {
			require.Equal(t, user.Data.AccountContinuityID, p.User.Data.AccountContinuityID)
			return nil
		}, func() (string, error) { minted = true; return "", failure })
	}))
	require.False(t, minted)
	loaded := dbo4userus.NewUserEntry(user.ID)
	require.NoError(t, db.Get(ctx, loaded.Record))
	require.Equal(t, user.Data.AccountContinuityID, loaded.Data.AccountContinuityID)
}
