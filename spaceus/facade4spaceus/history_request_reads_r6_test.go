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

func TestHistoryR6RequestPagesBindAdmissionAndFailClosedOnNativeReadErrors(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6reqread")
	old := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	now := old.Add(20 * 24 * time.Hour)
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", old, c.PrivateMembershipSubjectMember, []string{"member"})
	h.registerContribution("shared", c.HistoryResourceKindCheckIn, "alice", old, c.HistoryVisibilityShared, "source", nil)
	for _, uid := range []string{"bob", "charlie", "dave"} {
		h.admitMemberAtomically(uid, "c_"+uid, "m_"+uid, "b_"+uid, now, c.PrivateMembershipSubjectMember, []string{"member"})
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := h.svc.RequestHistoryAccess(ctx, tx, c.RequestHistoryAccessRequest{SpaceID: h.spaceID, RequestID: "req_" + uid, ViewerUID: uid, ContributorUID: "alice", Now: now})
			return err
		}))
	}
	query := c.ReadHistoryRequestsQuery{SpaceID: h.spaceID, ActorUID: "alice", Role: c.HistoryRequestRoleContributor, PageSize: 1, Now: now}
	first, err := h.testReadHistoryRequests(context.Background(), db, query)
	require.NoError(t, err)
	require.Len(t, first.Requests, 1)
	require.NotEmpty(t, first.NextCursor)
	query.Cursor = first.NextCursor
	second, err := h.testReadHistoryRequests(context.Background(), db, query)
	require.NoError(t, err)
	require.Len(t, second.Requests, 1)
	require.NotEqual(t, first.Requests[0].RequestID, second.Requests[0].RequestID)
	failure := errors.New("r6 request page encoder failed")
	svc := *h.svc
	svc.cursorJSONEncoder = func(any) ([]byte, error) { return nil, failure }
	query.Cursor = ""
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out, err := svc.ReadHistoryRequests(ctx, tx, query)
		require.ErrorIs(t, err, failure)
		require.Empty(t, out)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	// The summary performs extra native slot/request reads. Sweep both this valid
	// path and the contributor's pending-decision page, not an invented reader.
	for _, path := range []string{"summary", "pending"} {
		call := func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			if path == "summary" {
				out, err := h.svc.ReadHistory(ctx, tx, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "bob", Now: now})
				if err == nil {
					require.Len(t, out.EarlierSummaries, 1)
					require.Equal(t, "req_bob", out.EarlierSummaries[0].OpenRequestID)
				} else {
					require.Empty(t, out)
				}
				return err
			}
			out, err := h.svc.ReadHistoryRequests(ctx, tx, query)
			if err == nil {
				require.Len(t, out.Requests, 1)
			} else {
				require.Empty(t, out)
			}
			return err
		}
		reads := 0
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			probe := &historyR4ReadFaultTx{ReadwriteTransaction: tx}
			err := call(ctx, probe)
			reads = probe.calls
			return err
		}))
		for at := 1; at <= reads; at++ {
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				probe := &historyR4ReadFaultTx{ReadwriteTransaction: tx, failAt: at, failure: failure}
				err := call(ctx, probe)
				require.True(t, probe.hit)
				require.Error(t, err)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
		}
	}

	// The live open-slot read and the eventual lapsed-request write are distinct
	// transaction boundaries. Failure in either must preserve the old request.
	oldRequestKey := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryRequestsCollection, "req_bob")
	for _, stage := range []string{"get_error", "set_error"} {
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			requestNow := now
			if stage == "set_error" {
				requestNow = now.Add(31 * 24 * time.Hour)
			}
			out, err := h.svc.RequestHistoryAccess(ctx, historyR4ResourceFaultTx{ReadwriteTransaction: tx, key: oldRequestKey.String(), mode: stage, err: failure}, c.RequestHistoryAccessRequest{SpaceID: h.spaceID, ViewerUID: "bob", ContributorUID: "alice", RequestID: "replacement", Now: requestNow})
			require.ErrorIs(t, err, failure)
			require.Empty(t, out)
			require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
			return nil
		}))
	}
	// Reusing a row ID in a different valid request pair is still a conflict.
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out, err := h.svc.RequestHistoryAccess(ctx, tx, c.RequestHistoryAccessRequest{SpaceID: h.spaceID, ViewerUID: "bob", ContributorUID: "alice", RequestID: "req_charlie", Now: now.Add(31 * 24 * time.Hour)})
		require.ErrorIs(t, err, c.ErrHistoryConflict)
		require.Empty(t, out)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	// A committed admission departure closes its pending decision on read even
	// when the old request bytes remain (no destructive background sweep).
	admKey := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryAdmissionsCollection, "adm_bob_m_bob")
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Delete(ctx, admKey) }))
	query.PageSize = 0
	query.IncludeResolved = true
	page, err := h.testReadHistoryRequests(context.Background(), db, query)
	require.NoError(t, err)
	found := false
	for _, req := range page.Requests {
		if req.RequestID == "req_bob" {
			found = true
			require.Equal(t, c.HistoryRequestClosedDeparture, req.Status)
		}
	}
	require.True(t, found)
	query.ActorUID = "bob"
	query.Role = c.HistoryRequestRoleViewer
	_, err = h.testReadHistoryRequests(context.Background(), db, query)
	require.ErrorIs(t, err, c.ErrHistoryForbidden)
	// Raw request with mismatched contributor incarnation is invisible, even if
	// its UID still matches a current contributor.
	reqKey := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryRequestsCollection, "req_charlie")
	var stored dbo4spaceus.HistoryRequestDbo
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(reqKey, &stored)))
	stored.ContributorAccountContinuityID = "0123456789abcdef0123456789abcdef"
	historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(reqKey, &stored))
	query.ActorUID = "alice"
	query.Role = c.HistoryRequestRoleContributor
	page, err = h.testReadHistoryRequests(context.Background(), db, query)
	require.NoError(t, err)
	for _, req := range page.Requests {
		require.NotEqual(t, "req_charlie", req.RequestID)
	}
}
