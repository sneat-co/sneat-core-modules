package facade4spaceus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
)

func TestHistoryR6PublicReadAndPublicationRejectCoordinatorHandles(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6handles")
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		coordinator := historyR6CoordinatorTx{ReadwriteTransaction: tx, db: db}
		out, err := h.svc.ReadHistory(ctx, coordinator, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "alice"})
		require.ErrorIs(t, err, c.ErrHistoryUnauthorized)
		require.Empty(t, out)
		requests, err := h.svc.ReadHistoryRequests(ctx, coordinator, c.ReadHistoryRequestsQuery{SpaceID: h.spaceID, ActorUID: "alice", Role: c.HistoryRequestRoleContributor})
		require.ErrorIs(t, err, c.ErrHistoryUnauthorized)
		require.Empty(t, requests)
		proof, err := h.svc.AuthorizeHistoryPublication(ctx, coordinator, c.AuthorizeHistoryPublicationRequest{SpaceID: h.spaceID})
		require.ErrorIs(t, err, c.ErrHistoryUnauthorized)
		require.False(t, proof.IsVerifiedByCore())
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
}
func TestHistoryR6AdmissionRequiresGateRolesAndBothMutationParticipants(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6admports")
	seedPrivateUser(t, db, "alice")
	req := c.BeginHistoryAdmissionRequest{SpaceID: h.spaceID, ViewerUID: "alice", ContactID: "c_alice", MembershipGeneration: "ma", BindingGeneration: "ba", AdmittedAt: time.Now().UTC()}
	svc := *h.svc
	svc.lifecycleAuthority = historyR6MalformedLifecycle{ChildSpaceLifecycleAuthority: h.lifecycleAuth}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := svc.PrepareBeginHistoryAdmissionInTransaction(ctx, tx, req)
		require.ErrorIs(t, err, facade.ErrBadRequest)
		require.ErrorContains(t, err, "parentSpaceID")
		require.Nil(t, plan)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	child := dbo4spaceus.NewSpaceEntry(h.spaceID)
	require.NoError(t, db.Get(context.Background(), child.Record))
	child.Data.InviteGate = ""
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, child.Record) }))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := h.svc.PrepareBeginHistoryAdmissionInTransaction(ctx, tx, req)
		require.ErrorIs(t, err, c.ErrPrivateMembershipForbidden)
		require.Nil(t, plan)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	for _, which := range []string{"contact", "reciprocal"} {
		svc := *h.svc
		if which == "contact" {
			svc.contactMutationParticipant = nil
		} else {
			svc.reciprocalMutationParticipant = nil
		}
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			plan, err := svc.PrepareEndHistoryAdmissionInTransaction(ctx, tx, c.EndHistoryAdmissionRequest{SpaceID: h.spaceID, ViewerUID: "alice", DepartedAt: time.Now().UTC()})
			require.ErrorIs(t, err, c.ErrPrivateMembershipUnavailable)
			require.Nil(t, plan)
			require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
			return nil
		}))
	}
}

// A faulty trusted participant can return a malformed plain snapshot; the
// consumer must reject it before asking either native mutation port to write.
type historyR6MalformedLifecycle struct{ c.ChildSpaceLifecycleAuthority }

func (p historyR6MalformedLifecycle) ReadSpaceLifecycleAndLineageInSession(ctx context.Context, tx dal.ReadTransaction, space coretypes.SpaceID) (c.SpaceLifecycleAndLineageSnapshot, error) {
	snap, err := p.ChildSpaceLifecycleAuthority.ReadSpaceLifecycleAndLineageInSession(ctx, tx, space)
	if err == nil {
		snap.ParentSpaceID = "bad/parent"
	}
	return snap, err
}
