package dal4windowus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/windowus/const4windowus"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var windowsCleanupRequest = contract4spaceus.SpaceDataCleanupRequest{SpaceID: "space1", ModuleID: const4windowus.ExtensionID}

func windowsCleanupIsEmpty(t *testing.T, db dal.DB) (empty bool) {
	t.Helper()
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		cleanup, err := SpaceDataCleanupParticipant().PrepareSpaceDataCleanup(ctx, tx, windowsCleanupRequest)
		require.NoError(t, err)
		empty = cleanup.IsEmpty()
		return nil
	}))
	return empty
}

func setRecord(t *testing.T, db dal.DB, key *dalrecord.Key) {
	t.Helper()
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(key, &map[string]any{"x": 1}))
	}))
}

func TestWindowsSpaceDataCleanup(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	assert.True(t, windowsCleanupIsEmpty(t, db))

	// A grant under a phantom ext/windows parent still refuses the deletion.
	setRecord(t, db, dbo4spaceus.NewSpaceModuleItemKey("space1", const4windowus.ExtensionID, const4windowus.GrantsCollection, "g1"))
	assert.False(t, windowsCleanupIsEmpty(t, db))

	other := sneatcoretesting.NewMemoryDB()
	setRecord(t, other, dbo4spaceus.NewSpaceModuleKey("space1", const4windowus.ExtensionID))
	assert.False(t, windowsCleanupIsEmpty(t, other), "the ext/windows record itself refuses too")
}

type failingWindowsTx struct {
	dal.ReadwriteTransaction
	failGet bool
}

var errWindowsRead = errors.New("read failed")

func (tx failingWindowsTx) Get(ctx context.Context, record dalrecord.Record) error {
	if tx.failGet {
		return errWindowsRead
	}
	return tx.ReadwriteTransaction.Get(ctx, record)
}

func (failingWindowsTx) ExecuteQueryToRecordsReader(context.Context, dal.Query) (dal.RecordsReader, error) {
	return nil, errWindowsRead
}

func TestWindowsSpaceDataCleanupReadErrors(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	for _, failGet := range []bool{true, false} {
		err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := SpaceDataCleanupParticipant().PrepareSpaceDataCleanup(ctx, failingWindowsTx{ReadwriteTransaction: tx, failGet: failGet}, windowsCleanupRequest)
			return err
		})
		require.ErrorIs(t, err, errWindowsRead)
	}
}
