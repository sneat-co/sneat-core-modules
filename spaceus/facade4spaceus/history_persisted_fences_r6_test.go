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

func TestHistoryR6MutationsRefuseCorruptResourceAndMissingActorAdmission(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6resfence")
	now := time.Now().UTC()
	adm := h.admitMemberAtomically("alice", "c_alice", "ma", "ba", now, c.PrivateMembershipSubjectMember, []string{"member"})
	res := h.registerContribution("source", c.HistoryResourceKindCheckIn, "alice", now, c.HistoryVisibilityShared, "original", nil)
	key := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryResourcesCollection, res.ResourceID)
	var original dbo4spaceus.HistoryResourceDbo
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(key, &original)))
	admKey := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryAdmissionsCollection, adm.AdmissionID)
	var originalAdm dbo4spaceus.HistoryAdmissionDbo
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(admKey, &originalAdm)))
	for _, name := range []string{"wrong_lineage", "bad_kind", "absent_resource", "missing_admission"} {
		t.Run(name, func(t *testing.T) {
			bad := original
			resource := res.ResourceID
			want := c.ErrHistoryNotFound
			switch name {
			case "wrong_lineage":
				bad.LineageID = "0123456789abcdef0123456789abcdef"
				historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(key, &bad))
			case "bad_kind":
				bad.Kind = ""
				historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(key, &bad))
			case "absent_resource":
				resource = "missing"
			case "missing_admission":
				require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					return tx.Delete(ctx, dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryAdmissionsCollection, adm.AdmissionID))
				}))
				want = c.ErrHistoryForbidden
			}
			for _, op := range []string{"visibility", "delete"} {
				require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					var err error
					if op == "visibility" {
						out, e := h.svc.SetItemVisibility(ctx, tx, c.SetHistoryVisibilityRequest{SpaceID: h.spaceID, ResourceID: resource, ActorUID: "alice", TargetVisibility: c.HistoryVisibilityPrivate})
						require.Empty(t, out)
						err = e
					} else {
						out, e := h.svc.DeleteHistoryResource(ctx, tx, c.DeleteHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: resource, ActorUID: "alice"})
						require.Empty(t, out)
						err = e
					}
					if name == "bad_kind" {
						require.ErrorContains(t, err, "kind")
					} else {
						require.ErrorIs(t, err, want)
					}
					require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
					return nil
				}))
			}
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				if err := tx.Set(ctx, r.NewRecordWithData(key, &original)); err != nil {
					return err
				}
				return tx.Set(ctx, r.NewRecordWithData(admKey, &originalAdm))
			}))
		})
	}
}

func TestHistoryR6ResolveAndRevokeRefuseReboundNativeAuthority(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6pairfence")
	old := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	now := old.Add(20 * 24 * time.Hour)
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", old, c.PrivateMembershipSubjectMember, []string{"member"})
	bob := h.admitMemberAtomically("bob", "c_bob", "mb", "bb", now, c.PrivateMembershipSubjectMember, []string{"member"})
	h.registerContribution("source", c.HistoryResourceKindCheckIn, "alice", old, c.HistoryVisibilityShared, "source", nil)
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := h.svc.RequestHistoryAccess(ctx, tx, c.RequestHistoryAccessRequest{SpaceID: h.spaceID, RequestID: "request", ViewerUID: "bob", ContributorUID: "alice", Now: now})
		return err
	}))
	reqKey := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryRequestsCollection, "request")
	var request dbo4spaceus.HistoryRequestDbo
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(reqKey, &request)))
	for _, name := range []string{"missing", "wrong_lineage", "contributor_incarnation", "viewer_missing", "viewer_incarnation", "version"} {
		t.Run(name, func(t *testing.T) {
			bad := request
			req := c.ResolveHistoryRequestInput{SpaceID: h.spaceID, RequestID: "request", ActorUID: "alice", Action: c.HistoryRequestActionGrant, Now: now}
			want := c.ErrHistoryForbidden
			switch name {
			case "missing":
				req.RequestID = "missing"
				want = c.ErrHistoryNotFound
			case "wrong_lineage":
				bad.LineageID = "0123456789abcdef0123456789abcdef"
				want = c.ErrHistoryNotFound
			case "contributor_incarnation":
				bad.ContributorAccountContinuityID = "0123456789abcdef0123456789abcdef"
			case "viewer_missing":
				bad.ViewerAdmissionID = "missing"
				want = c.ErrHistoryInvalidState
			case "viewer_incarnation":
				bad.ViewerAccountContinuityID = "0123456789abcdef0123456789abcdef"
				want = c.ErrHistoryInvalidState
			case "version":
				req.ExpectedAuthorityVersion = request.AuthorityVersion + 1
				want = c.ErrHistoryConflict
			}
			historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(reqKey, &bad))
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				out, err := h.svc.ResolveHistoryRequest(ctx, tx, req)
				require.ErrorIs(t, err, want)
				require.Empty(t, out)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
		})
	}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, r.NewRecordWithData(reqKey, &request))
	}))
	var grant c.ResolveHistoryRequestResult
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		grant, err = h.svc.ResolveHistoryRequest(ctx, tx, c.ResolveHistoryRequestInput{SpaceID: h.spaceID, RequestID: "request", ActorUID: "alice", Action: c.HistoryRequestActionGrant, Now: now})
		return err
	}))
	grantKey := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryGrantsCollection, grant.Grant.GrantID)
	var original dbo4spaceus.HistoryGrantDbo
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(grantKey, &original)))
	failure := errors.New("r6 grant invalidation failed")
	for _, name := range []string{"lineage", "incarnation", "prepare_error", "nil_plan", "negative_remaining", "legacy_scan_key"} {
		t.Run(name, func(t *testing.T) {
			bad := original
			svc := *h.svc
			req := c.RevokeHistoryGrantRequest{SpaceID: h.spaceID, GrantID: grant.Grant.GrantID, ActorUID: "alice", ViewerUID: "bob", ViewerAdmissionID: bob.AdmissionID, Now: now}
			want := c.ErrHistoryErasureIncomplete
			switch name {
			case "lineage":
				bad.LineageID = "0123456789abcdef0123456789abcdef"
				want = c.ErrHistoryNotFound
			case "incarnation":
				bad.ContributorAccountContinuityID = "0123456789abcdef0123456789abcdef"
				want = c.ErrHistoryForbidden
			case "legacy_scan_key":
				bad.ScanKey = ""
			default:
				svc.sourceParticipant = historyR6CleanupPort{HistorySourceParticipant: h.sourceStore, mode: name, failure: failure}
				if name == "prepare_error" {
					want = failure
				}
			}
			historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(grantKey, &bad))
			abort := errors.New("r6 valid legacy revocation rollback")
			err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				out, err := svc.RevokeHistoryGrant(ctx, tx, req)
				if name == "legacy_scan_key" {
					require.NoError(t, err)
					require.Equal(t, c.HistoryGrantRevoked, out.Status)
					return abort
				}
				require.ErrorIs(t, err, want)
				require.Empty(t, out)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			})
			if name == "legacy_scan_key" {
				require.ErrorIs(t, err, abort)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
