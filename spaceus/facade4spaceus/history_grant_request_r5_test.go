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

func TestHistoryR5StoredGrantBindingCannotAuthorizeOldPayload(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r5grant")
	old := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	now := old.Add(20 * 24 * time.Hour)
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", old, c.PrivateMembershipSubjectMember, []string{"member"})
	h.admitMemberAtomically("bob", "c_bob", "mb", "bb", now, c.PrivateMembershipSubjectMember, []string{"member"})
	res := h.registerContribution("old_shared", c.HistoryResourceKindCheckIn, "alice", old, c.HistoryVisibilityShared, "old granted bytes", nil)
	var resolved c.ResolveHistoryRequestResult
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := h.svc.RequestHistoryAccess(ctx, tx, c.RequestHistoryAccessRequest{SpaceID: h.spaceID, RequestID: "request_bob", ViewerUID: "bob", ContributorUID: "alice", Now: now})
		return err
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		resolved, err = h.svc.ResolveHistoryRequest(ctx, tx, c.ResolveHistoryRequestInput{SpaceID: h.spaceID, RequestID: "request_bob", ActorUID: "alice", Action: c.HistoryRequestActionGrant, Now: now})
		return err
	}))
	require.NotNil(t, resolved.Grant)
	key := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryGrantsCollection, resolved.Grant.GrantID)
	var original dbo4spaceus.HistoryGrantDbo
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(key, &original)))
	for _, tc := range []struct {
		name   string
		change func(*dbo4spaceus.HistoryGrantDbo)
	}{
		{"revoked", func(v *dbo4spaceus.HistoryGrantDbo) { v.Status = c.HistoryGrantRevoked }},
		{"lineage", func(v *dbo4spaceus.HistoryGrantDbo) { v.LineageID = "0123456789abcdef0123456789abcdef" }},
		{"contributor", func(v *dbo4spaceus.HistoryGrantDbo) { v.ContributorUID = "other" }},
		{"contributor_incarnation", func(v *dbo4spaceus.HistoryGrantDbo) {
			v.ContributorAccountContinuityID = "0123456789abcdef0123456789abcdef"
		}},
		{"viewer", func(v *dbo4spaceus.HistoryGrantDbo) { v.ViewerUID = "other" }},
		{"viewer_incarnation", func(v *dbo4spaceus.HistoryGrantDbo) { v.ViewerAccountContinuityID = "0123456789abcdef0123456789abcdef" }},
		{"admission", func(v *dbo4spaceus.HistoryGrantDbo) { v.ViewerAdmissionID = "old_admission" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := original
			tc.change(&bad)
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				return tx.Set(ctx, dalrecord.NewRecordWithData(key, &bad))
			}))
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				out, err := h.svc.ReadHistory(ctx, tx, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "bob", ResourceID: res.ResourceID, Now: now})
				require.ErrorIs(t, err, c.ErrHistoryNotFound)
				require.Empty(t, out)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
		})
	}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(key, &original))
	}))
	out, err := h.testReadHistory(context.Background(), db, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "bob", ResourceID: res.ResourceID, Now: now})
	require.NoError(t, err)
	require.Len(t, out.Items, 1)
}

func TestHistoryR5RequestListsFilterStaleIdentityAndResolution(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r5request")
	old := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	now := old.Add(20 * 24 * time.Hour)
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", old, c.PrivateMembershipSubjectMember, []string{"member"})
	h.admitMemberAtomically("bob", "c_bob", "mb", "bb", now, c.PrivateMembershipSubjectMember, []string{"member"})
	h.registerContribution("old_shared", c.HistoryResourceKindCheckIn, "alice", old, c.HistoryVisibilityShared, "source", nil)
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := h.svc.RequestHistoryAccess(ctx, tx, c.RequestHistoryAccessRequest{SpaceID: h.spaceID, RequestID: "pending", ViewerUID: "bob", ContributorUID: "alice", Now: now})
		return err
	}))
	key := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryRequestsCollection, "pending")
	var original dbo4spaceus.HistoryRequestDbo
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(key, &original)))
	for _, tc := range []struct {
		name   string
		actor  string
		role   c.HistoryRequestQueryRole
		change func(*dbo4spaceus.HistoryRequestDbo)
	}{
		{"contributor", "alice", c.HistoryRequestRoleContributor, func(v *dbo4spaceus.HistoryRequestDbo) { v.ContributorUID = "other" }},
		{"contributor_incarnation", "alice", c.HistoryRequestRoleContributor, func(v *dbo4spaceus.HistoryRequestDbo) {
			v.ContributorAccountContinuityID = "0123456789abcdef0123456789abcdef"
		}},
		{"viewer", "bob", c.HistoryRequestRoleViewer, func(v *dbo4spaceus.HistoryRequestDbo) { v.ViewerUID = "other" }},
		{"viewer_incarnation", "bob", c.HistoryRequestRoleViewer, func(v *dbo4spaceus.HistoryRequestDbo) {
			v.ViewerAccountContinuityID = "0123456789abcdef0123456789abcdef"
		}},
		{"admission", "bob", c.HistoryRequestRoleViewer, func(v *dbo4spaceus.HistoryRequestDbo) { v.ViewerAdmissionID = "old" }},
		{"resolved", "alice", c.HistoryRequestRoleContributor, func(v *dbo4spaceus.HistoryRequestDbo) { v.Status = c.HistoryRequestDeclined }},
		{"expired", "alice", c.HistoryRequestRoleContributor, func(v *dbo4spaceus.HistoryRequestDbo) { v.ExpiresAt = now }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := original
			tc.change(&bad)
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				return tx.Set(ctx, dalrecord.NewRecordWithData(key, &bad))
			}))
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				out, err := h.svc.ReadHistoryRequests(ctx, tx, c.ReadHistoryRequestsQuery{SpaceID: h.spaceID, ActorUID: tc.actor, Role: tc.role, Now: now})
				require.NoError(t, err)
				require.Empty(t, out.Requests)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
		})
	}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(key, &original))
	}))
	out, err := h.testReadHistoryRequests(context.Background(), db, c.ReadHistoryRequestsQuery{SpaceID: h.spaceID, ActorUID: "alice", Role: c.HistoryRequestRoleContributor, Now: now})
	require.NoError(t, err)
	require.Len(t, out.Requests, 1)
	require.Equal(t, "pending", out.Requests[0].RequestID)
}
