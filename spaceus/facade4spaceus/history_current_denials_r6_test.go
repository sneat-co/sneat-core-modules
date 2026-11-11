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
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
)

func TestHistoryR6CurrentReadAndResourceMutationsRefuseStaleNativeFacts(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6denials")
	now := time.Now().UTC()
	adm := h.admitMemberAtomically("alice", "c_alice", "ma", "ba", now, c.PrivateMembershipSubjectMember, []string{"member"})
	res := h.registerContribution("source", c.HistoryResourceKindCheckIn, "alice", now, c.HistoryVisibilityShared, "source bytes", nil)
	key := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryResourcesCollection, res.ResourceID)
	var resource dbo4spaceus.HistoryResourceDbo
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(key, &resource)))
	for _, name := range []string{"missing_viewer", "membership_port", "empty_source_ref", "archived", "version", "source_version", "registration_actor", "registration_member", "registration_conflict", "registration_clock"} {
		t.Run(name, func(t *testing.T) {
			svc := *h.svc
			read := c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "alice", ResourceID: res.ResourceID, Now: now}
			vis := c.SetHistoryVisibilityRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID, ActorUID: "alice", TargetVisibility: c.HistoryVisibilityPrivate}
			reg := c.RegisterHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID, Kind: res.Kind, ActorUID: "alice", ContributorUID: "alice", SourceRef: res.SourceRef, SourceVersion: res.SourceVersion, CreatedAt: now}
			want := c.ErrHistoryForbidden
			isRead, isReg := false, false
			switch name {
			case "missing_viewer":
				read.ViewerUID = "missing"
				want = c.ErrHistoryNotFound
				isRead = true
			case "membership_port":
				svc.membershipAuthority = nil
				want = c.ErrPrivateMembershipUnavailable
				isRead = true
			case "empty_source_ref":
				bad := resource
				bad.SourceRef = ""
				historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(key, &bad))
				want = c.ErrHistoryStaleAuthority
				isRead = true
			case "archived":
				child := dbo4spaceus.NewSpaceEntry(h.spaceID)
				require.NoError(t, db.Get(context.Background(), child.Record))
				child.Data.Status = dbmodels.StatusArchived
				require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, child.Record) }))
				want = c.ErrHistoryNotFound
				isRead = true
			case "version":
				vis.ExpectedAuthorityVersion = res.AuthorityVersion + 1
				want = c.ErrHistoryConflict
			case "source_version":
				vis.ExpectedSourceVersion = "stale"
				want = c.ErrHistoryConflict
			case "registration_actor":
				reg.ActorUID = "stranger"
				isReg = true
			case "registration_member":
				reg.ActorUID = "stranger"
				reg.ContributorUID = "stranger"
				isReg = true
				want = c.ErrPrivateMembershipForbidden
			case "registration_conflict":
				bad := resource
				bad.AuthorityVersion++
				bad.SourceRef = "another"
				historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(key, &bad))
				isReg = true
				want = c.ErrHistoryConflict
			case "registration_clock":
				svc.now = func() time.Time { return time.Time{} }
				reg.ResourceID = "fresh"
				isReg = true
				var src dalTestHistorySourceDbo
				require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(h.sourceStore.sourceKey(h.spaceID, h.lineageID, res.ResourceID), &src)))
				src.ResourceID = "fresh"
				require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					return tx.Set(ctx, r.NewRecordWithData(h.sourceStore.sourceKey(h.spaceID, h.lineageID, "fresh"), &src))
				}))
			}
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				var err error
				if isRead {
					out, e := svc.ReadHistory(ctx, tx, read)
					require.Empty(t, out)
					err = e
				} else if isReg {
					out, e := svc.RegisterHistoryResource(ctx, tx, reg)
					require.Empty(t, out)
					err = e
				} else {
					out, e := svc.SetItemVisibility(ctx, tx, vis)
					require.Empty(t, out)
					err = e
				}
				if name == "registration_clock" {
					require.ErrorContains(t, err, "history resource timestamps and authorityVersion are required")
				} else {
					require.ErrorIs(t, err, want)
				}
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				return tx.Set(ctx, r.NewRecordWithData(key, &resource))
			}))
			if name == "archived" {
				child := dbo4spaceus.NewSpaceEntry(h.spaceID)
				require.NoError(t, db.Get(context.Background(), child.Record))
				child.Data.Status = dbmodels.StatusActive
				require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, child.Record) }))
			}
		})
	}

	failure := errors.New("r6 visibility lifecycle read failed")
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out, err := h.svc.SetItemVisibility(ctx, historyR4ResourceFaultTx{ReadwriteTransaction: tx, key: dbo4spaceus.NewSpaceEntry(h.spaceID).Key.String(), mode: "get_error", err: failure}, c.SetHistoryVisibilityRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID, ActorUID: "alice", TargetVisibility: c.HistoryVisibilityPrivate})
		require.ErrorIs(t, err, c.ErrChildSpaceLifecycleUnavailable)
		require.Empty(t, out)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	// Source authority is not a replacement for a current native membership.
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out, err := h.svc.SetItemVisibility(ctx, tx, c.SetHistoryVisibilityRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID, ActorUID: "missing", TargetVisibility: c.HistoryVisibilityPrivate})
		require.ErrorIs(t, err, c.ErrPrivateMembershipForbidden)
		require.Empty(t, out)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	// Unknown kinds from corrupt/legacy resource rows are never requestable.
	invalid := resource
	invalid.Kind = "unregistered"
	historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(key, &invalid))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		ok, _, _, err := h.svc.hasOlderSharedItemsForContributorInSession(ctx, tx, h.spaceID, h.lineageID, "alice", now.Add(20*24*time.Hour))
		require.NoError(t, err)
		require.False(t, ok)
		return nil
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, r.NewRecordWithData(key, &resource))
	}))
	// A valid private-membership proof cannot replace its missing native history
	// admission, even for a replay of an existing registration.
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Delete(ctx, dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryAdmissionsCollection, adm.AdmissionID))
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := h.svc.RegisterHistoryResource(ctx, tx, c.RegisterHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID, Kind: res.Kind, ActorUID: "alice", ContributorUID: "alice", SourceRef: res.SourceRef, SourceVersion: res.SourceVersion, CreatedAt: now})
		require.ErrorIs(t, err, c.ErrHistoryForbidden)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
}
