package facade4spaceus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/stretchr/testify/require"
)

func TestHistoryR6ErasedPlaceholderNeverReadsRetainedSourcePayload(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6placeholder")
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	for _, uid := range []string{"alice", "bob"} {
		h.admitMemberAtomically(uid, "c_"+uid, "m_"+uid, "b_"+uid, now, c.PrivateMembershipSubjectMember, []string{"member"})
	}
	res := h.registerContribution("erased", c.HistoryResourceKindCheckIn, "alice", now, c.HistoryVisibilityShared, "pending cleanup must stay private", nil)
	key := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryResourcesCollection, res.ResourceID)
	var resource dbo4spaceus.HistoryResourceDbo
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(key, &resource)))
	resource.Status = c.HistoryResourceStatusTombstoned
	resource.Tombstone = &c.HistoryTombstone{Kind: c.HistoryTombstoneErasedContributor, DeletedAt: now}
	resource.ContributorUID, resource.ContributorAccountContinuityID, resource.SourceRef, resource.SourceVersion = "", "", "", ""
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(key, &resource))
	}))
	out, err := h.testReadHistory(context.Background(), db, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "bob", ResourceID: res.ResourceID, Now: now})
	require.NoError(t, err)
	require.Len(t, out.Items, 1)
	require.True(t, out.Items[0].ErasedPlaceholder)
	require.Equal(t, c.ErasedContributorPlaceholderText, out.Items[0].PlaceholderText)
	require.Nil(t, out.Items[0].SourcePayload)
	require.Empty(t, out.Items[0].ContributorUID)
	denied, err := h.testReadHistory(context.Background(), db, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "bob", ResourceID: res.ResourceID, Kinds: []c.HistoryResourceKind{c.HistoryResourceKindComment}, Now: now})
	require.ErrorIs(t, err, c.ErrHistoryNotFound)
	require.Empty(t, denied)
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		empty, err := h.svc.ReadHistory(ctx, tx, c.ReadHistoryRequest{SpaceID: h.spaceID})
		require.ErrorIs(t, err, c.ErrHistoryUnauthorized)
		require.Empty(t, empty)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	var source dalTestHistorySourceDbo
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(h.sourceStore.sourceKey(h.spaceID, h.lineageID, res.ResourceID), &source)))
	require.Equal(t, "pending cleanup must stay private", source.Text)
}
