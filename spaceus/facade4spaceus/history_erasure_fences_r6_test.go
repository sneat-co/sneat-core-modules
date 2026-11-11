package facade4spaceus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	r "github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/stretchr/testify/require"
)

func TestHistoryR6ErasureRefusesReboundAdmissionCleanupAndInvalidStoredResource(t *testing.T) {
	for _, name := range []string{"wrong_lineage", "missing_target", "rebound_admission", "invalid_kind", "foreign_cleanup"} {
		t.Run(name, func(t *testing.T) {
			db := newProtectedMemoryDB(t)
			h := newHistoryTestHarness(t, db, "r6erasebound")
			now := time.Now().UTC()
			adm := h.admitMemberAtomically("alice", "c_alice", "ma", "ba", now, c.PrivateMembershipSubjectMember, []string{"member"})
			res := h.registerContribution("first", c.HistoryResourceKindCheckIn, "alice", now, c.HistoryVisibilityShared, "keep on refusal", nil)
			req := c.EraseHistoryContributorRequest{SpaceID: h.spaceID, ContributorUID: "alice", ActorUID: "alice", Now: now.Add(time.Hour)}
			want := c.ErrHistoryForbidden
			switch name {
			case "wrong_lineage":
				req.ExpectedLineageID = "0123456789abcdef0123456789abcdef"
				want = c.ErrSpaceLineageMismatch
			case "missing_target":
				req.TargetAdmissionID = "missing"
				want = r.ErrRecordNotFound
			case "rebound_admission":
				key := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryAdmissionsCollection, adm.AdmissionID)
				var row dbo4spaceus.HistoryAdmissionDbo
				require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(key, &row)))
				row.ViewerUID = "foreign"
				historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(key, &row))
				want = c.ErrHistoryStaleAuthority
			case "invalid_kind":
				key := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryResourcesCollection, res.ResourceID)
				var row dbo4spaceus.HistoryResourceDbo
				require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(key, &row)))
				row.Kind = ""
				historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(key, &row))
			case "foreign_cleanup":
				h.registerContribution("second", c.HistoryResourceKindCheckIn, "alice", now, c.HistoryVisibilityShared, "second source", nil)
				req.BatchLimit = 1
				require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					out, err := h.svc.EraseHistoryContributor(ctx, tx, req)
					require.NoError(t, err)
					require.False(t, out.Complete)
					return nil
				}))
				key := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryCleanupsCollection, dbo4spaceus.HistoryContributorErasureCleanupID("alice", adm.ViewerAccountContinuityID))
				var row dbo4spaceus.HistoryCleanupDbo
				require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(key, &row)))
				row.TargetContributorUID = "foreign"
				historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(key, &row))
			}
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				out, err := h.svc.EraseHistoryContributor(ctx, tx, req)
				if name == "invalid_kind" {
					require.ErrorContains(t, err, "kind")
				} else {
					require.ErrorIs(t, err, want)
				}
				require.Empty(t, out)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
		})
	}
}
func TestHistoryR6RootGatedMigrationAndSystemErasureUseActualRootPrincipal(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6rootops")
	seedPrivateUser(t, db, "alice")
	now := time.Now().UTC()
	parent := dbo4spaceus.NewSpaceEntry(h.parentID)
	require.NoError(t, db.Get(context.Background(), parent.Record))
	user := dbo4userus.NewUserEntry("alice")
	require.NoError(t, db.Get(context.Background(), user.Record))
	var adm c.HistoryAdmission
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		adm, err = h.svc.BeginHistoryAdmission(ctx, tx, c.BeginHistoryAdmissionRequest{SpaceID: h.parentID, ViewerUID: "alice", ContactID: "c_root_alice", MembershipGeneration: "ma", BindingGeneration: "ba", AdmittedAt: now})
		return err
	}))
	sys := &c.VerifySystemPrincipalParams{SpaceID: h.parentID, Gate: h.gate, ExpectedUserID: h.reservedSystemUID, ContactID: h.systemContactID, RequiredRole: "nh-system", ExpectedMembershipGeneration: "mgen-boot-1", ExpectedBindingGeneration: "bgen-boot-1"}
	source := &dalTestHistorySourceDbo{LineageID: parent.Data.LineageID, ResourceID: "root_migration", Kind: c.HistoryResourceKindCheckIn, ContributorUID: "alice", AccountContinuityID: user.Data.AccountContinuityID, SourceRef: "root/source", SourceVersion: "v1", SourceIdentity: "root-legacy", StorageGeneration: "gen_1", CreatedAt: now, Visibility: c.HistoryVisibilityShared, Text: "root source", VersionCounter: 1}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, r.NewRecordWithData(h.sourceStore.sourceKey(h.parentID, parent.Data.LineageID, source.ResourceID), source))
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out, err := h.svc.RegisterHistoryResource(ctx, tx, c.RegisterHistoryResourceRequest{SpaceID: h.parentID, ResourceID: source.ResourceID, Kind: source.Kind, ActorUID: h.reservedSystemUID, ContributorUID: "alice", SourceRef: source.SourceRef, SourceVersion: source.SourceVersion, CreatedAt: now, Migration: &c.HistoryMigrationProvenance{SourceIdentity: source.SourceIdentity, SystemPrincipal: sys}})
		require.NoError(t, err)
		require.Equal(t, c.HistoryResourceStatusActive, out.Status)
		return nil
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out, err := h.svc.EraseHistoryContributor(ctx, tx, c.EraseHistoryContributorRequest{SpaceID: h.parentID, ContributorUID: "alice", ActorUID: h.reservedSystemUID, SystemPrincipal: sys, TargetAdmissionID: adm.AdmissionID, TargetAccountContinuityID: user.Data.AccountContinuityID, Now: now.Add(time.Hour)})
		require.NoError(t, err)
		require.True(t, out.Complete)
		return nil
	}))
	var native dbo4spaceus.HistoryAdmissionDbo
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(h.parentID, parent.Data.LineageID, dbo4spaceus.HistoryAdmissionsCollection, adm.AdmissionID), &native)))
	require.Equal(t, c.HistoryAdmissionEnded, native.Status)
}
