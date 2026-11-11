package facade4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	r "github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/stretchr/testify/require"
)

func TestHistoryR6SummaryErasureVersionUpdatesRollbackAndIgnoreUnregisteredAuthority(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6summary")
	now := time.Now().UTC()
	for _, uid := range []string{"alice", "bob"} {
		h.admitMemberAtomically(uid, "c_"+uid, "m_"+uid, "b_"+uid, now, c.PrivateMembershipSubjectMember, []string{"member"})
	}
	own := h.registerContribution("alice", c.HistoryResourceKindCheckIn, "alice", now, c.HistoryVisibilityShared, "alice private content", nil)
	summary := h.registerContribution("summary", c.HistoryResourceKindSummary, "bob", now, c.HistoryVisibilityShared, "summary", map[string]string{"alice": "erase alice line", "bob": "retain bob line"})
	summaryKey := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryResourcesCollection, summary.ResourceID)
	sourceKey := h.sourceStore.sourceKey(h.spaceID, h.lineageID, summary.ResourceID)
	var original dalTestHistorySourceDbo
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(sourceKey, &original)))
	// A native source may exist before its history authority is registered. Its
	// Alice line must still be scrubbed without creating new authority for it.
	unregistered := original
	unregistered.ResourceID = "pending_summary"
	unregistered.SourceRef = "source/pending_summary"
	orphanKey := h.sourceStore.sourceKey(h.spaceID, h.lineageID, unregistered.ResourceID)
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, r.NewRecordWithData(orphanKey, &unregistered))
	}))
	req := c.EraseHistoryContributorRequest{SpaceID: h.spaceID, ContributorUID: "alice", ActorUID: "alice", Now: now.Add(time.Hour)}
	failure := errors.New("r6 summary authority synchronization failed")
	for _, mode := range []string{"get_error", "set_error"} {
		err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			out, err := h.svc.EraseHistoryContributor(ctx, historyR4ResourceFaultTx{ReadwriteTransaction: tx, key: summaryKey.String(), mode: mode, err: failure}, req)
			require.Empty(t, out)
			return err
		})
		require.ErrorIs(t, err, failure)
		var after dalTestHistorySourceDbo
		require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(sourceKey, &after)))
		require.Equal(t, original, after)
		var native dbo4spaceus.HistoryResourceDbo
		require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryResourcesCollection, own.ResourceID), &native)))
		require.Equal(t, own, native.ToContract())
	}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		svc := *h.svc
		svc.sourceParticipant = historyR6CleanupPort{HistorySourceParticipant: h.sourceStore, mode: "blank_version"}
		out, err := svc.EraseHistoryContributor(ctx, tx, req)
		require.True(t, out.Complete)
		return err
	}))
	for _, key := range []*r.Key{sourceKey, orphanKey} {
		var src dalTestHistorySourceDbo
		require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(key, &src)))
		require.NotContains(t, src.SummaryLines, "alice")
		require.Equal(t, "retain bob line", src.SummaryLines["bob"])
		require.Equal(t, "v2", src.SourceVersion)
	}
	var native dbo4spaceus.HistoryResourceDbo
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(summaryKey, &native)))
	require.Equal(t, "v2", native.SourceVersion)
	require.Equal(t, summary.AuthorityVersion+1, native.AuthorityVersion)
	exists, err := db.Exists(context.Background(), dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryResourcesCollection, unregistered.ResourceID))
	require.NoError(t, err)
	require.False(t, exists)
	exists, err = db.Exists(context.Background(), dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryResourcesCollection, "unproven_optional_version"))
	require.NoError(t, err)
	require.False(t, exists)
}
