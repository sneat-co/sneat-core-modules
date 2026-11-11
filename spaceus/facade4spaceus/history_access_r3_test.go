package facade4spaceus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/stretchr/testify/require"
)

func TestNativeHistoryR3_ErasureAccountIncarnations(t *testing.T) {
	exerciseHistoryErasureIncarnations(t, newProtectedMemoryDB(t), "r3memory")
}

// The same persisted multi-batch scenario runs on memory and the owned native
// Firestore SDK backend. No participant authorizes erasure from UID alone.
func exerciseHistoryErasureIncarnations(t *testing.T, db dal.DB, suffix string) {
	h := newHistoryTestHarness(t, db, suffix)
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	oldAdm := h.admitMemberAtomically("alice", "c_old", "m_old", "b_old", now, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	h.admitMemberAtomically("bob", "c_bob", "mb", "bb", now, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	for _, id := range []string{"z_old_0", "z_old_1", "z_old_2"} {
		h.registerContribution(id, contract4spaceus.HistoryResourceKindCheckIn, "alice", now, contract4spaceus.HistoryVisibilityPrivate, "old original bytes", nil)
		h.seedDerivedCopy("copy_"+id, id, "alice", "bob", "old publication")
		h.registerContribution("summary_"+id, contract4spaceus.HistoryResourceKindSummary, "bob", now, contract4spaceus.HistoryVisibilityShared, "old summary", map[string]string{"alice": "old Alice line", "bob": "Bob line"})
	}
	erase := func(req contract4spaceus.EraseHistoryContributorRequest) (out contract4spaceus.EraseHistoryContributorResult, err error) {
		err = runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			out, err = h.svc.EraseHistoryContributor(ctx, tx, req)
			return err
		})
		return
	}
	oldRequest := contract4spaceus.EraseHistoryContributorRequest{SpaceID: h.spaceID, ContributorUID: "alice", ActorUID: "alice", BatchLimit: 1}
	first, err := erase(oldRequest)
	require.NoError(t, err)
	require.False(t, first.Complete)
	oldCleanupID := dbo4spaceus.HistoryContributorErasureCleanupID("alice", oldAdm.ViewerAccountContinuityID)
	oldCleanupKey := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryCleanupsCollection, oldCleanupID)
	var oldCleanup dbo4spaceus.HistoryCleanupDbo
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(oldCleanupKey, &oldCleanup)))
	require.Equal(t, oldAdm.ViewerAccountContinuityID, oldCleanup.OriginalAccountContinuity)
	// Recreate the native account at the same UID. The old cleanup stays pending.
	fresh, err := dbo4userus.NewAccountContinuityID()
	require.NoError(t, err)
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		user := dbo4userus.NewUserEntry("alice")
		if err := tx.Get(ctx, user.Record); err != nil {
			return err
		}
		user.Data.AccountContinuityID = fresh
		user.Data.CreatedAt = now.Add(time.Hour)
		return tx.Set(ctx, user.Record)
	}))
	newAdm := h.admitMemberAtomically("alice", "c_new", "m_new", "b_new", now.Add(time.Hour), contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	require.NotEqual(t, oldAdm.ViewerAccountContinuityID, newAdm.ViewerAccountContinuityID)
	for _, id := range []string{"a_new_0", "a_new_1", "a_new_2"} {
		h.registerContribution(id, contract4spaceus.HistoryResourceKindCheckIn, "alice", now.Add(time.Hour), contract4spaceus.HistoryVisibilityPrivate, "new private bytes", nil)
		h.seedDerivedCopy("copy_"+id, id, "alice", "bob", "new publication")
		h.registerContribution("summary_"+id, contract4spaceus.HistoryResourceKindSummary, "bob", now.Add(time.Hour), contract4spaceus.HistoryVisibilityShared, "new summary", map[string]string{"alice": "new Alice line", "bob": "Bob line"})
	}
	// A recreated account cannot request the old target or adopt its cleanup.
	bad := oldRequest
	bad.TargetAccountContinuityID = oldAdm.ViewerAccountContinuityID
	bad.TargetAdmissionID = oldAdm.AdmissionID
	_, err = erase(bad)
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryForbidden)
	bad.TargetAccountContinuityID = ""
	_, err = erase(bad)
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryForbidden, "old admission alone cannot be adopted")
	system := &contract4spaceus.VerifySystemPrincipalParams{SpaceID: h.parentID, Gate: h.gate, ExpectedUserID: h.reservedSystemUID, ContactID: h.systemContactID, RequiredRole: "nh-system", ExpectedMembershipGeneration: "mgen-boot-1", ExpectedBindingGeneration: "bgen-boot-1"}
	bad.ActorUID = h.reservedSystemUID
	bad.SystemPrincipal = system
	bad.TargetAccountContinuityID = ""
	bad.TargetAdmissionID = ""
	_, err = erase(bad)
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryForbidden)
	bad.TargetAccountContinuityID = fresh
	bad.TargetAdmissionID = oldAdm.AdmissionID
	_, err = erase(bad)
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryForbidden)
	// New resources sort before the retained old resources and exceed a batch.
	// Every later batch must select the same incarnation, including content whose
	// native resource has already become a tombstone.
	total := 0
	complete := false
	for batch := 0; batch < 12 && !complete; batch++ {
		out, e := erase(oldRequest)
		require.NoError(t, e)
		if batch == 0 {
			require.False(t, out.Complete)
		}
		total += out.ErasedResourceCount
		complete = out.Complete
	}
	require.True(t, complete)
	require.Equal(t, 3, total)
	var retainedCleanup dbo4spaceus.HistoryCleanupDbo
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(oldCleanupKey, &retainedCleanup)))
	require.Equal(t, oldCleanup, retainedCleanup, "new incarnation must never advance old pending cleanup")
	newCleanupID := dbo4spaceus.HistoryContributorErasureCleanupID("alice", fresh)
	require.NotEqual(t, oldCleanupID, newCleanupID)
	var currentCleanup dbo4spaceus.HistoryCleanupDbo
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryCleanupsCollection, newCleanupID), &currentCleanup)))
	require.Equal(t, fresh, currentCleanup.OriginalAccountContinuity)
	require.Equal(t, dbo4spaceus.HistoryCleanupCompleted, currentCleanup.Status)
	// Old resources not removed by the first old batch remain intact. Each old
	// summary/copy that survived that batch must remain byte-for-byte unchanged.
	remainingOldSources, remainingOldCopies, remainingOldLines := 0, 0, 0
	for _, id := range []string{"z_old_0", "z_old_1", "z_old_2"} {
		var src dalTestHistorySourceDbo
		if e := db.Get(context.Background(), dalrecord.NewRecordWithData(h.sourceStore.sourceKey(h.spaceID, h.lineageID, id), &src)); e == nil {
			remainingOldSources++
			var authority dbo4spaceus.HistoryResourceDbo
			require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryResourcesCollection, id), &authority)))
			require.Equal(t, contract4spaceus.HistoryResourceStatusActive, authority.Status)
			require.Equal(t, oldAdm.ViewerAccountContinuityID, authority.ContributorAccountContinuityID)
			require.Equal(t, "old original bytes", src.Text)
			require.Equal(t, oldAdm.ViewerAccountContinuityID, src.AccountContinuityID)
		} else {
			require.True(t, dalrecord.IsNotFound(e))
		}
		var copy dalTestDerivedCopyDbo
		if e := db.Get(context.Background(), dalrecord.NewRecordWithData(h.sourceStore.derivedKey(h.spaceID, "copy_"+id), &copy)); e == nil {
			remainingOldCopies++
			require.Equal(t, "old publication", copy.Text)
			require.Equal(t, oldAdm.ViewerAccountContinuityID, copy.AccountContinuityID)
		} else {
			require.True(t, dalrecord.IsNotFound(e))
		}
		var summary dalTestHistorySourceDbo
		require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(h.sourceStore.sourceKey(h.spaceID, h.lineageID, "summary_"+id), &summary)))
		if line, ok := summary.SummaryLines["alice"]; ok {
			remainingOldLines++
			require.Equal(t, "old Alice line", line)
			require.Equal(t, oldAdm.ViewerAccountContinuityID, summary.SummaryAccountContinuity["alice"])
		}
	}
	require.Equal(t, 2, remainingOldSources)
	require.Equal(t, 2, remainingOldCopies)
	require.Equal(t, 2, remainingOldLines)
	for _, id := range []string{"a_new_0", "a_new_1", "a_new_2"} {
		var src dalTestHistorySourceDbo
		require.True(t, dalrecord.IsNotFound(db.Get(context.Background(), dalrecord.NewRecordWithData(h.sourceStore.sourceKey(h.spaceID, h.lineageID, id), &src))))
		var copy dalTestDerivedCopyDbo
		require.True(t, dalrecord.IsNotFound(db.Get(context.Background(), dalrecord.NewRecordWithData(h.sourceStore.derivedKey(h.spaceID, "copy_"+id), &copy))))
		var summary dalTestHistorySourceDbo
		require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(h.sourceStore.sourceKey(h.spaceID, h.lineageID, "summary_"+id), &summary)))
		require.NotContains(t, summary.SummaryLines, "alice")
		require.Equal(t, "Bob line", summary.SummaryLines["bob"])
	}
	h.admitMemberAtomically("alice", "c_later", "m_later", "b_later", now.Add(2*time.Hour), contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	h.registerContribution("new_after", contract4spaceus.HistoryResourceKindCheckIn, "alice", now.Add(2*time.Hour), contract4spaceus.HistoryVisibilityPrivate, "new surviving bytes", nil)
	h.seedDerivedCopy("copy_new_after", "new_after", "alice", "bob", "new surviving publication")
	h.registerContribution("summary_new_after", contract4spaceus.HistoryResourceKindSummary, "bob", now.Add(2*time.Hour), contract4spaceus.HistoryVisibilityShared, "new surviving summary", map[string]string{"alice": "new surviving line", "bob": "Bob line"})
	// Established system authority can resume the explicitly verified OLD target,
	// using its original persisted admission, independently of current UID state.
	oldRequest.ActorUID = h.reservedSystemUID
	oldRequest.SystemPrincipal = system
	oldRequest.TargetAccountContinuityID = oldAdm.ViewerAccountContinuityID
	oldRequest.TargetAdmissionID = oldAdm.AdmissionID
	complete = false
	for batch := 0; batch < 12 && !complete; batch++ {
		out, e := erase(oldRequest)
		require.NoError(t, e)
		complete = out.Complete
	}
	require.True(t, complete)
	var surviving dalTestHistorySourceDbo
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(h.sourceStore.sourceKey(h.spaceID, h.lineageID, "new_after"), &surviving)))
	require.Equal(t, "new surviving bytes", surviving.Text)
	require.Equal(t, fresh, surviving.AccountContinuityID)
	var survivingCopy dalTestDerivedCopyDbo
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(h.sourceStore.derivedKey(h.spaceID, "copy_new_after"), &survivingCopy)))
	require.Equal(t, "new surviving publication", survivingCopy.Text)
	require.Equal(t, fresh, survivingCopy.AccountContinuityID)
	var survivingSummary dalTestHistorySourceDbo
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(h.sourceStore.sourceKey(h.spaceID, h.lineageID, "summary_new_after"), &survivingSummary)))
	require.Equal(t, "new surviving line", survivingSummary.SummaryLines["alice"])
	require.Equal(t, fresh, survivingSummary.SummaryAccountContinuity["alice"])
	var currentPointer dbo4spaceus.HistoryActiveAdmissionDbo
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryActiveAdmissionsCollection, "alice"), &currentPointer)))
	require.Equal(t, fresh, currentPointer.ViewerAccountContinuityID)

}
