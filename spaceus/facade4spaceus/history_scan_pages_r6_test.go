package facade4spaceus

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	r "github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/stretchr/testify/require"
)

func TestHistoryR6BoundedHiddenHistoryAndResolvedRequestsAdvanceWithoutRepeats(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6scans")
	old := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
	now := old.Add(70 * 24 * time.Hour)
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", old, c.PrivateMembershipSubjectMember, []string{"member"})
	h.admitMemberAtomically("bob", "c_bob", "mb", "bb", now, c.PrivateMembershipSubjectMember, []string{"member"})
	res := h.registerContribution("original", c.HistoryResourceKindCheckIn, "alice", old, c.HistoryVisibilityShared, "retained old source", nil)
	var resource dbo4spaceus.HistoryResourceDbo
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryResourcesCollection, res.ResourceID), &resource)))
	var source dalTestHistorySourceDbo
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(h.sourceStore.sourceKey(h.spaceID, h.lineageID, res.ResourceID), &source)))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		for i := 0; i < 204; i++ {
			id := fmt.Sprintf("old_%03d", i)
			when := old.Add(time.Duration(i) * time.Hour)
			if i >= 100 {
				when = when.Add(31 * 24 * time.Hour)
			}
			row := resource
			row.ResourceID = id
			row.CreatedAt = when
			row.OrderKey = dbo4spaceus.HistoryOrderKey(when, id)
			src := source
			src.ResourceID = id
			src.CreatedAt = when
			if err := tx.Set(ctx, r.NewRecordWithData(h.sourceStore.sourceKey(h.spaceID, h.lineageID, id), &src)); err != nil {
				return err
			}
			if err := tx.Set(ctx, r.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryResourcesCollection, id), &row)); err != nil {
				return err
			}
		}
		return nil
	}))
	query := c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "bob", PageSize: 1, Now: now}
	first, err := h.testReadHistory(context.Background(), db, query)
	require.NoError(t, err)
	require.Empty(t, first.Items)
	require.Len(t, first.EarlierSummaries, 1)
	require.Equal(t, 200, first.EarlierSummaries[0].TotalShared)
	require.Len(t, first.EarlierSummaries[0].Months, 2)
	require.NotEmpty(t, first.NextCursor)
	query.Cursor = first.NextCursor
	second, err := h.testReadHistory(context.Background(), db, query)
	require.NoError(t, err)
	require.Empty(t, second.Items)
	require.Len(t, second.EarlierSummaries, 1)
	require.Equal(t, 5, second.EarlierSummaries[0].TotalShared)
	require.Empty(t, second.NextCursor)
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := h.svc.RequestHistoryAccess(ctx, tx, c.RequestHistoryAccessRequest{SpaceID: h.spaceID, RequestID: "request", ViewerUID: "bob", ContributorUID: "alice", Now: now})
		return err
	}))
	var request dbo4spaceus.HistoryRequestDbo
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryRequestsCollection, "request"), &request)))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		for i := 0; i < 401; i++ {
			row := request
			row.RequestID = fmt.Sprintf("resolved_%03d", i)
			row.OrderKey = dbo4spaceus.HistoryOrderKey(now.Add(time.Duration(i)*time.Microsecond), row.RequestID)
			row.Status = c.HistoryRequestDeclined
			row.ResolvedAt = &now
			if err := tx.Set(ctx, r.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryRequestsCollection, row.RequestID), &row)); err != nil {
				return err
			}
		}
		return nil
	}))
	page := c.ReadHistoryRequestsQuery{SpaceID: h.spaceID, ActorUID: "alice", Role: c.HistoryRequestRoleContributor, IncludeResolved: true, PageSize: c.MaxHistoryPageSize, Now: now}
	seen := map[string]bool{}
	for n := 0; n < 5; n++ {
		out, err := h.testReadHistoryRequests(context.Background(), db, page)
		require.NoError(t, err)
		require.NotEmpty(t, out.Requests)
		for _, req := range out.Requests {
			require.False(t, seen[req.RequestID], "cursor repeated native request %s", req.RequestID)
			seen[req.RequestID] = true
		}
		if out.NextCursor == "" {
			break
		}
		page.Cursor = out.NextCursor
	}
	require.Len(t, seen, 402)
}
