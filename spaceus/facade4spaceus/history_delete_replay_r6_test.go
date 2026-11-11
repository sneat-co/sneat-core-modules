package facade4spaceus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	r "github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/stretchr/testify/require"
)

func TestHistoryR6OwnerDeleteRecoveryAndReplayRequireOriginalCleanupOwner(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6deleteretry")
	now := time.Now().UTC()
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", now, c.PrivateMembershipSubjectMember, []string{"member"})
	res := h.registerContribution("delete", c.HistoryResourceKindCheckIn, "alice", now, c.HistoryVisibilityShared, "deleted source", nil)
	h.seedDerivedCopy("copy1", res.ResourceID, "alice", "reader", "copy1")
	h.seedDerivedCopy("copy2", res.ResourceID, "alice", "reader", "copy2")
	req := c.DeleteHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID, ActorUID: "alice", CleanupBatchLimit: 1, Now: now}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out, err := h.svc.DeleteHistoryResource(ctx, tx, req)
		require.NoError(t, err)
		require.True(t, out.Tombstoned)
		require.False(t, out.CleanupComplete)
		require.Equal(t, 1, out.RemainingCleanupCount)
		return nil
	}))
	key := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryCleanupsCollection, dbo4spaceus.HistoryResourceCleanupID(res.ResourceID))
	var cleanup dbo4spaceus.HistoryCleanupDbo
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(key, &cleanup)))
	// Older pending receipts omit optional originalKind. The immutable resource
	// kind must still drive cleanup; deleted source bytes cannot be resurrected.
	cleanup.OriginalKind = ""
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, r.NewRecordWithData(key, &cleanup))
	}))
	var completed c.DeleteHistoryResourceResult
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		completed, err = h.svc.DeleteHistoryResource(ctx, tx, req)
		require.True(t, completed.CleanupComplete)
		return err
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out, err := h.svc.DeleteHistoryResource(ctx, tx, req)
		require.NoError(t, err)
		require.Equal(t, completed, out)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(key, &cleanup)))
	cleanup.OriginalContributorUID = "foreign"
	historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(key, &cleanup))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out, err := h.svc.DeleteHistoryResource(ctx, tx, req)
		require.ErrorIs(t, err, c.ErrHistoryNotFound)
		require.Empty(t, out)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	exists, err := db.Exists(context.Background(), h.sourceStore.sourceKey(h.spaceID, h.lineageID, res.ResourceID))
	require.NoError(t, err)
	require.False(t, exists)
}
