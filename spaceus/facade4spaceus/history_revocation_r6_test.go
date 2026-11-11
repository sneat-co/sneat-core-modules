package facade4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
)

func TestHistoryR6GrantRevocationResolvesCurrentNativeAdmission(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6revoke")
	old := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	now := old.Add(20 * 24 * time.Hour)
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", old, c.PrivateMembershipSubjectMember, []string{"member"})
	h.admitMemberAtomically("bob", "c_bob", "mb", "bb", now, c.PrivateMembershipSubjectMember, []string{"member"})
	res := h.registerContribution("old_shared", c.HistoryResourceKindCheckIn, "alice", old, c.HistoryVisibilityShared, "old shared bytes", nil)
	var grant c.ResolveHistoryRequestResult
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := h.svc.RequestHistoryAccess(ctx, tx, c.RequestHistoryAccessRequest{SpaceID: h.spaceID, RequestID: "request", ViewerUID: "bob", ContributorUID: "alice", Now: now})
		return err
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		grant, err = h.svc.ResolveHistoryRequest(ctx, tx, c.ResolveHistoryRequestInput{SpaceID: h.spaceID, RequestID: "request", ActorUID: "alice", Action: c.HistoryRequestActionGrant, Now: now})
		return err
	}))
	require.NotNil(t, grant.Grant)
	request := c.RevokeHistoryGrantRequest{SpaceID: h.spaceID, ActorUID: "alice", ViewerUID: "bob", Now: now}
	for _, tc := range []struct {
		name   string
		change func(*c.RevokeHistoryGrantRequest)
		want   error
	}{
		{"actor", func(v *c.RevokeHistoryGrantRequest) { v.ActorUID = "" }, c.ErrHistoryUnauthorized},
		{"lineage", func(v *c.RevokeHistoryGrantRequest) { v.ExpectedLineageID = "0123456789abcdef0123456789abcdef" }, c.ErrSpaceLineageMismatch},
		{"viewer_token", func(v *c.RevokeHistoryGrantRequest) { v.ViewerUID = "bad/id" }, facade.ErrBadRequest},
		{"missing_viewer", func(v *c.RevokeHistoryGrantRequest) { v.ViewerUID = "" }, facade.ErrBadRequest},
		{"missing_admission", func(v *c.RevokeHistoryGrantRequest) { v.ViewerUID = "missing" }, facade.ErrBadRequest},
		{"grant_token", func(v *c.RevokeHistoryGrantRequest) { v.GrantID = "bad/id" }, facade.ErrBadRequest},
		{"missing_grant", func(v *c.RevokeHistoryGrantRequest) { v.GrantID = "missing" }, c.ErrHistoryNotFound},
		{"wrong_contributor", func(v *c.RevokeHistoryGrantRequest) { v.ActorUID = "bob"; v.GrantID = grant.Grant.GrantID }, c.ErrHistoryForbidden},
		{"version", func(v *c.RevokeHistoryGrantRequest) { v.ExpectedAuthorityVersion = grant.Grant.AuthorityVersion + 1 }, c.ErrHistoryConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := request
			tc.change(&req)
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				out, err := h.svc.RevokeHistoryGrant(ctx, tx, req)
				require.ErrorIs(t, err, tc.want)
				require.Empty(t, out)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
		})
	}

	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out, err := h.svc.RequestHistoryAccess(ctx, tx, c.RequestHistoryAccessRequest{SpaceID: h.spaceID, ViewerUID: "bob", ContributorUID: "alice", RequestID: "while_granted", Now: now})
		require.ErrorIs(t, err, c.ErrHistoryInvalidState)
		require.Empty(t, out)
		out, err = h.svc.RequestHistoryAccess(ctx, tx, c.RequestHistoryAccessRequest{SpaceID: h.spaceID, ViewerUID: "alice", ContributorUID: "alice", Now: now})
		require.ErrorIs(t, err, c.ErrHistoryInvalidState)
		require.Empty(t, out)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))

	failure := errors.New("r6 current grant pointer read failed")
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		key := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryActiveAdmissionsCollection, "bob")
		out, err := h.svc.RevokeHistoryGrant(ctx, historyR4ResourceFaultTx{ReadwriteTransaction: tx, key: key.String(), mode: "get_error", err: failure}, request)
		require.ErrorIs(t, err, failure)
		require.Empty(t, out)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	for _, missing := range []string{"membership", "source"} {
		svc := *h.svc
		want := c.ErrPrivateMembershipUnavailable
		if missing == "membership" {
			svc.membershipAuthority = nil
		} else {
			svc.sourceParticipant = nil
			want = c.ErrHistoryStaleAuthority
		}
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := svc.RevokeHistoryGrant(ctx, tx, request)
			require.ErrorIs(t, err, want)
			require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
			return nil
		}))
	}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		revoked, err := h.svc.RevokeHistoryGrant(ctx, tx, request)
		require.Equal(t, grant.Grant.GrantID, revoked.GrantID)
		require.Equal(t, c.HistoryGrantRevoked, revoked.Status)
		return err
	}))
	out, err := h.testReadHistory(context.Background(), db, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "bob", ResourceID: res.ResourceID, Now: now})
	require.ErrorIs(t, err, c.ErrHistoryNotFound)
	require.Empty(t, out)
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := h.svc.RevokeHistoryGrant(ctx, tx, request)
		require.ErrorIs(t, err, c.ErrHistoryInvalidState)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
}

func TestHistoryR6RegrantAfterRevocationIncrementsExistingNativeAuthority(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6regrant")
	old := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	now := old.Add(20 * 24 * time.Hour)
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", old, c.PrivateMembershipSubjectMember, []string{"member"})
	h.admitMemberAtomically("bob", "c_bob", "mb", "bb", now, c.PrivateMembershipSubjectMember, []string{"member"})
	h.registerContribution("old", c.HistoryResourceKindCheckIn, "alice", old, c.HistoryVisibilityShared, "source", nil)
	var grants []c.HistoryGrant
	for _, id := range []string{"first", "second"} {
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := h.svc.RequestHistoryAccess(ctx, tx, c.RequestHistoryAccessRequest{SpaceID: h.spaceID, ViewerUID: "bob", ContributorUID: "alice", RequestID: id, Now: now})
			return err
		}))
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			out, err := h.svc.ResolveHistoryRequest(ctx, tx, c.ResolveHistoryRequestInput{SpaceID: h.spaceID, RequestID: id, ActorUID: "alice", Action: c.HistoryRequestActionGrant, Now: now})
			require.NoError(t, err)
			grants = append(grants, *out.Grant)
			return nil
		}))
		if id == "first" {
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				_, err := h.svc.RevokeHistoryGrant(ctx, tx, c.RevokeHistoryGrantRequest{SpaceID: h.spaceID, GrantID: grants[0].GrantID, ActorUID: "alice", Now: now})
				return err
			}))
		}
	}
	require.Equal(t, grants[0].GrantID, grants[1].GrantID)
	require.Equal(t, grants[0].AuthorityVersion+2, grants[1].AuthorityVersion)
	key := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryGrantsCollection, grants[1].GrantID)
	var native dbo4spaceus.HistoryGrantDbo
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(key, &native)))
	native.ScanKey = ""
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(key, &native))
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out, err := h.svc.EraseHistoryContributor(ctx, tx, c.EraseHistoryContributorRequest{SpaceID: h.spaceID, ContributorUID: "alice", ActorUID: "alice", Now: now})
		require.NoError(t, err)
		require.Equal(t, 1, out.RevokedGrantCount)
		require.True(t, out.Complete)
		return nil
	}))
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(key, &native)))
	require.Equal(t, c.HistoryGrantRevoked, native.Status)
	require.Equal(t, native.GrantID, native.ScanKey)

}
