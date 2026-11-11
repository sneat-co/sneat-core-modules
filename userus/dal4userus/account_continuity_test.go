package dal4userus

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"time"
)

func TestNativeAccountContinuity_ProducerRecreationAndImmutability(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	const uid = "native_identity"
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), uid)
	create := func() (id string) {
		require.NoError(t, RunUserWorker(ctx, false, func(_ facade.ContextWithUser, _ dal.ReadwriteTransaction, p *UserWorkerParams) error {
			id = p.User.Data.AccountContinuityID
			require.NoError(t, dbo4userus.ValidateAccountContinuityID(id), "identity must exist before dependent native records are created")
			valid := createValidUserEntry(uid)
			valid.Data.AccountContinuityID = id
			*p.User.Data = *valid.Data
			p.User.Record.MarkAsChanged()
			return nil
		}))
		return
	}
	first := create()
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Delete(ctx, dbo4userus.NewUserKey(uid))
	}))
	second := create()
	require.NotEqual(t, first, second)
	forged, err := dbo4userus.NewAccountContinuityID()
	require.NoError(t, err)
	err = RunUserWorker(ctx, true, func(_ facade.ContextWithUser, _ dal.ReadwriteTransaction, p *UserWorkerParams) error {
		p.User.Data.AccountContinuityID = forged
		p.User.Record.MarkAsChanged()
		return nil
	})
	require.ErrorContains(t, err, "cannot replace native account continuity")
	err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return TxUpdateUser(ctx, tx, time.Now(), dbo4userus.NewUserKey(uid), []update.Update{update.ByFieldName("accountContinuityId", forged)})
	})
	require.ErrorContains(t, err, "cannot be updated")
	loaded := dbo4userus.NewUserEntry(uid)
	require.NoError(t, db.Get(ctx, loaded.Record))
	require.Equal(t, second, loaded.Data.AccountContinuityID)
}
