package facade4spaceus

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
)

func TestHistoryR5PublicCursorsBindViewerPurposeAndAdmission(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r5cursor")
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", now, c.PrivateMembershipSubjectMember, []string{"member"})
	h.admitMemberAtomically("bob", "c_bob", "mb", "bb", now, c.PrivateMembershipSubjectMember, []string{"member"})
	for _, id := range []string{"first", "second", "third"} {
		h.registerContribution(id, c.HistoryResourceKindCheckIn, "alice", now, c.HistoryVisibilityShared, "publicly authorized source", nil)
	}
	first, err := h.testReadHistory(context.Background(), db, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "bob", PageSize: 1, Now: now})
	require.NoError(t, err)
	require.Len(t, first.Items, 1)
	require.NotEmpty(t, first.NextCursor)
	second, err := h.testReadHistory(context.Background(), db, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "bob", PageSize: 1, Cursor: first.NextCursor, Now: now})
	require.NoError(t, err)
	require.Len(t, second.Items, 1)
	require.NotEqual(t, first.Items[0].ResourceID, second.Items[0].ResourceID)
	parts := strings.Split(first.NextCursor, ".")
	require.Len(t, parts, 2)
	for _, token := range []string{"not-a-cursor", "a.b.c", "%%%." + parts[1], parts[0] + ".not-hex", parts[0] + ".00"} {
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			out, err := h.svc.ReadHistory(ctx, tx, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "bob", Cursor: token, Now: now})
			require.ErrorIs(t, err, c.ErrHistoryStaleAuthority)
			require.Empty(t, out)
			require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
			return nil
		}))
	}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out, err := h.svc.ReadHistory(ctx, tx, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "alice", Cursor: first.NextCursor, Now: now})
		require.ErrorIs(t, err, c.ErrHistoryForbidden)
		require.Empty(t, out)
		requests, err := h.svc.ReadHistoryRequests(ctx, tx, c.ReadHistoryRequestsQuery{SpaceID: h.spaceID, ActorUID: "bob", Role: c.HistoryRequestRoleViewer, Cursor: first.NextCursor, Now: now})
		require.ErrorIs(t, err, facade.ErrBadRequest)
		require.Empty(t, requests)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	// Depart/rejoin is a real committed native transition. A cursor from the old
	// admission must not become authority for the same UID's later admission.
	h.departMemberAtomically("bob", "c_bob", now.Add(time.Hour))
	h.admitMemberAtomically("bob", "c_bob2", "mb2", "bb2", now.Add(2*time.Hour), c.PrivateMembershipSubjectMember, []string{"member"})
	out, err := h.testReadHistory(context.Background(), db, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "bob", Cursor: first.NextCursor, Now: now.Add(3 * time.Hour)})
	require.ErrorIs(t, err, c.ErrHistoryStaleAuthority)
	require.Empty(t, out)
	fresh, err := h.testReadHistory(context.Background(), db, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "bob", PageSize: 1, Now: now.Add(3 * time.Hour)})
	require.NoError(t, err)
	require.Len(t, fresh.Items, 1)
	require.NotEqual(t, first.NextCursor, fresh.NextCursor)
}
