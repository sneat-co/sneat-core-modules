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

func TestHistoryR5StoredAdmissionCorruptionCannotExposePayload(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r5corrupt")
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", now, c.PrivateMembershipSubjectMember, []string{"member"})
	admission := h.admitMemberAtomically("bob", "c_bob", "mb", "bb", now, c.PrivateMembershipSubjectMember, []string{"member"})
	res := h.registerContribution("shared", c.HistoryResourceKindCheckIn, "alice", now, c.HistoryVisibilityShared, "authorized payload", nil)
	ptrKey := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryActiveAdmissionsCollection, "bob")
	admKey := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryAdmissionsCollection, admission.AdmissionID)
	var pointer dbo4spaceus.HistoryActiveAdmissionDbo
	var stored dbo4spaceus.HistoryAdmissionDbo
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(ptrKey, &pointer)))
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(admKey, &stored)))
	write := func(key *dalrecord.Key, data any) {
		t.Helper()
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(ctx, dalrecord.NewRecordWithData(key, data))
		}))
	}
	checkDenied := func(t *testing.T, want error) {
		t.Helper()
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			out, err := h.svc.ReadHistory(ctx, tx, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "bob", ResourceID: res.ResourceID, Now: now})
			require.ErrorIs(t, err, want)
			require.Empty(t, out)
			require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
			return nil
		}))
	}
	for _, tc := range []struct {
		name   string
		change func(*dbo4spaceus.HistoryActiveAdmissionDbo)
	}{
		{"lineage", func(v *dbo4spaceus.HistoryActiveAdmissionDbo) { v.LineageID = "0123456789abcdef0123456789abcdef" }},
		{"viewer", func(v *dbo4spaceus.HistoryActiveAdmissionDbo) { v.ViewerUID = "other" }},
		{"admission", func(v *dbo4spaceus.HistoryActiveAdmissionDbo) { v.AdmissionID = "" }},
		{"incarnation", func(v *dbo4spaceus.HistoryActiveAdmissionDbo) {
			v.ViewerAccountContinuityID = "0123456789abcdef0123456789abcdef"
		}},
	} {
		t.Run("pointer_"+tc.name, func(t *testing.T) {
			v := pointer
			tc.change(&v)
			write(ptrKey, &v)
			checkDenied(t, c.ErrHistoryNotFound)
			write(ptrKey, &pointer)
		})
	}
	for _, tc := range []struct {
		name   string
		change func(*dbo4spaceus.HistoryAdmissionDbo)
		want   error
	}{
		{"ended", func(v *dbo4spaceus.HistoryAdmissionDbo) { v.Status = c.HistoryAdmissionEnded }, c.ErrHistoryNotFound},
		{"lineage", func(v *dbo4spaceus.HistoryAdmissionDbo) { v.LineageID = "0123456789abcdef0123456789abcdef" }, c.ErrHistoryNotFound},
		{"viewer", func(v *dbo4spaceus.HistoryAdmissionDbo) { v.ViewerUID = "other" }, c.ErrHistoryNotFound},
		{"incarnation", func(v *dbo4spaceus.HistoryAdmissionDbo) {
			v.ViewerAccountContinuityID = "0123456789abcdef0123456789abcdef"
		}, c.ErrHistoryNotFound},
		{"contact", func(v *dbo4spaceus.HistoryAdmissionDbo) { v.ContactID = "other_contact" }, c.ErrHistoryStaleAuthority},
		{"membership", func(v *dbo4spaceus.HistoryAdmissionDbo) { v.MembershipGeneration = "rotated" }, c.ErrHistoryStaleAuthority},
		{"binding", func(v *dbo4spaceus.HistoryAdmissionDbo) { v.BindingGeneration = "rotated" }, c.ErrHistoryStaleAuthority},
		{"event", func(v *dbo4spaceus.HistoryAdmissionDbo) { v.AuthorityEventID = "" }, c.ErrHistoryStaleAuthority},
	} {
		t.Run("admission_"+tc.name, func(t *testing.T) {
			v := stored
			tc.change(&v)
			write(admKey, &v)
			checkDenied(t, tc.want)
			write(admKey, &stored)
		})
	}
	// Missing rows must be indistinguishable from the corrupted bindings above.
	for _, key := range []*dalrecord.Key{ptrKey, admKey} {
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Delete(ctx, key) }))
		checkDenied(t, c.ErrHistoryNotFound)
		if key.String() == ptrKey.String() {
			write(key, &pointer)
		} else {
			write(key, &stored)
		}
	}
	positive, err := h.testReadHistory(context.Background(), db, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "bob", ResourceID: res.ResourceID, Now: now})
	require.NoError(t, err)
	require.Len(t, positive.Items, 1)
	require.Equal(t, res.ResourceID, positive.Items[0].ResourceID)
}

func TestHistoryR5StoredResourceStatusCannotExposePayload(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r5resource")
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	for _, uid := range []string{"alice", "bob"} {
		h.admitMemberAtomically(uid, "c_"+uid, "m_"+uid, "b_"+uid, now, c.PrivateMembershipSubjectMember, []string{"member"})
	}
	res := h.registerContribution("r5resource", c.HistoryResourceKindCheckIn, "alice", now, c.HistoryVisibilityShared, "shared source", nil)
	key := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryResourcesCollection, res.ResourceID)
	var original dbo4spaceus.HistoryResourceDbo
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(key, &original)))
	for _, tc := range []struct {
		name   string
		change func(*dbo4spaceus.HistoryResourceDbo)
	}{
		{"lineage", func(v *dbo4spaceus.HistoryResourceDbo) { v.LineageID = "0123456789abcdef0123456789abcdef" }},
		{"unregistered_kind", func(v *dbo4spaceus.HistoryResourceDbo) { v.Kind = "unregistered" }},
		{"quarantined", func(v *dbo4spaceus.HistoryResourceDbo) {
			v.Status = c.HistoryResourceStatusQuarantined
			v.QuarantineReason = "ambiguous"
		}},
		{"deleted", func(v *dbo4spaceus.HistoryResourceDbo) {
			v.Status = c.HistoryResourceStatusTombstoned
			v.Tombstone = &c.HistoryTombstone{Kind: c.HistoryTombstoneDeleted, DeletedAt: now}
		}},
		{"private", func(v *dbo4spaceus.HistoryResourceDbo) { v.Visibility = c.HistoryVisibilityPrivate }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := original
			tc.change(&changed)
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				return tx.Set(ctx, dalrecord.NewRecordWithData(key, &changed))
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
