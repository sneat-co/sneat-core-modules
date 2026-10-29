// Copyright 2026 Sneat.app

package dal4sso

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func prepareSSOCleanup(t *testing.T, tx dal.ReadwriteTransaction) (contract4spaceus.SpaceDataCleanup, error) {
	t.Helper()
	return SpaceDataCleanupParticipant().PrepareSpaceDataCleanup(context.Background(), tx,
		contract4spaceus.SpaceDataCleanupRequest{SpaceID: "space1", ModuleID: "sso"})
}

func TestSSOSpaceDataCleanup(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	run := func(t *testing.T) (empty bool) {
		require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			cleanup, err := prepareSSOCleanup(t, tx)
			require.NoError(t, err)
			empty = cleanup.IsEmpty()
			return nil
		}))
		return empty
	}
	assert.True(t, run(t), "no SSO config: nothing to keep")

	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, record.NewRecordWithData(configKey("space1"), &map[string]any{"spaceID": "space1"}))
	}))
	assert.False(t, run(t), "an SSO config refuses the deletion")
}

type failingSSOGetTx struct{ dal.ReadwriteTransaction }

var errSSORead = errors.New("read failed")

func (failingSSOGetTx) Get(context.Context, record.Record) error { return errSSORead }

func TestSSOSpaceDataCleanupReadError(t *testing.T) {
	_, err := prepareSSOCleanup(t, failingSSOGetTx{})
	require.ErrorIs(t, err, errSSORead)
}
