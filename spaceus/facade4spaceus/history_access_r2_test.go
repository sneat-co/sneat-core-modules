package facade4spaceus

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/stretchr/testify/require"
)

type alteredMembershipParticipant struct {
	contract4spaceus.PrivateMembershipMutationParticipant
	alter    func(*contract4spaceus.VerifiedPrivateMembershipEvent)
	applyErr error
}
type alteredMembershipPlan struct {
	contract4spaceus.PreparedPrivateMembershipMutation
	alter    func(*contract4spaceus.VerifiedPrivateMembershipEvent)
	applyErr error
}

func (p alteredMembershipParticipant) PrepareMembershipMutationInTransaction(ctx context.Context, tx dal.ReadwriteTransaction, r contract4spaceus.PrivateMembershipMutationRequest) (contract4spaceus.PreparedPrivateMembershipMutation, error) {
	plan, err := p.PrivateMembershipMutationParticipant.PrepareMembershipMutationInTransaction(ctx, tx, r)
	if err != nil {
		return nil, err
	}
	return alteredMembershipPlan{plan, p.alter, p.applyErr}, nil
}
func (p alteredMembershipPlan) VerifiedEvent() (contract4spaceus.VerifiedPrivateMembershipEvent, error) {
	e, err := p.PreparedPrivateMembershipMutation.VerifiedEvent()
	if p.alter != nil {
		p.alter(&e)
	}
	return e, err
}
func (p alteredMembershipPlan) Apply(ctx context.Context, tx dal.ReadwriteTransaction) error {
	if err := p.PreparedPrivateMembershipMutation.Apply(ctx, tx); err != nil {
		return err
	}
	return p.applyErr
}

func TestNativeHistoryR2_MembershipEventsAndRollback(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r2events")
	seedPrivateUser(t, db, "alice")
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	req := contract4spaceus.BeginHistoryAdmissionRequest{SpaceID: h.spaceID, ViewerUID: "alice", ContactID: "c_alice", MembershipGeneration: "mg", BindingGeneration: "bg", AdmittedAt: now}
	begin := func() error {
		return runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := h.svc.BeginHistoryAdmission(ctx, tx, req)
			return err
		})
	}
	original := h.svc.contactMutationParticipant
	h.svc.contactMutationParticipant = nil
	require.ErrorIs(t, begin(), contract4spaceus.ErrPrivateMembershipUnavailable)
	for _, alter := range []func(*contract4spaceus.VerifiedPrivateMembershipEvent){
		func(e *contract4spaceus.VerifiedPrivateMembershipEvent) { e.OccurredAt = e.OccurredAt.Add(-time.Hour) },
		func(e *contract4spaceus.VerifiedPrivateMembershipEvent) { e.ContactID = "another_contact" },
		func(e *contract4spaceus.VerifiedPrivateMembershipEvent) { e.BindingGeneration = "rotated" },
		func(e *contract4spaceus.VerifiedPrivateMembershipEvent) { e.ParentSpaceID = "other_parent" },
	} {
		h.svc.contactMutationParticipant = alteredMembershipParticipant{PrivateMembershipMutationParticipant: original, alter: alter}
		require.ErrorIs(t, begin(), contract4spaceus.ErrHistoryConflict)
	}
	failure := errors.New("native participant apply failure")
	h.svc.contactMutationParticipant = original
	h.svc.reciprocalMutationParticipant = alteredMembershipParticipant{PrivateMembershipMutationParticipant: original, applyErr: failure}
	require.ErrorIs(t, begin(), failure)
	var cont dalTestContinuityDbo
	require.True(t, dalrecord.IsNotFound(db.Get(context.Background(), dalrecord.NewRecordWithData(h.membershipStore.continuityKey(h.spaceID, "alice"), &cont))))
	var adm dbo4spaceus.HistoryAdmissionDbo
	require.True(t, dalrecord.IsNotFound(db.Get(context.Background(), dalrecord.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryAdmissionsCollection, "mg"), &adm))))
	h.svc.reciprocalMutationParticipant = original
	require.NoError(t, begin())
	// Rotate both canonical providers and contact to a new binding but leave the
	// admission unchanged: a fresh proof cannot revive the stale history binding.
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		u := dbo4userus.NewUserEntry("alice")
		if err := tx.Get(ctx, u.Record); err != nil {
			return err
		}
		plan, err := original.PrepareMembershipMutationInTransaction(ctx, tx, contract4spaceus.PrivateMembershipMutationRequest{Action: contract4spaceus.PrivateMembershipMutationAdmit, SpaceID: h.spaceID, ParentSpaceID: h.parentID, InviteGate: h.gate, ActorUID: "alice", AccountContinuityID: u.Data.AccountContinuityID, ContactID: "c_alice", SubjectKind: contract4spaceus.PrivateMembershipSubjectMember, Roles: []string{"member"}, MembershipGeneration: "mg", BindingGeneration: "new_bg", OccurredAt: now})
		if err != nil {
			return err
		}
		return plan.Apply(ctx, tx)
	}))
	_, err := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "alice"})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryStaleAuthority)
}

func TestNativeHistoryR2_SourceProvenanceAndRequiredParticipants(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r2source")
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("alice", "c_a", "ma", "ba", now, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	h.admitMemberAtomically("bob", "c_b", "mb", "bb", now, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	res := h.registerContribution("owned", contract4spaceus.HistoryResourceKindCheckIn, "alice", now, contract4spaceus.HistoryVisibilityPrivate, "private", nil)
	req := contract4spaceus.RegisterHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID, Kind: res.Kind, ActorUID: "bob", ContributorUID: "bob", SourceRef: res.SourceRef, SourceVersion: res.SourceVersion, CreatedAt: now, InitialVisibility: res.Visibility}
	register := func() error {
		return runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := h.svc.RegisterHistoryResource(ctx, tx, req)
			return err
		})
	}
	require.ErrorIs(t, register(), contract4spaceus.ErrHistoryForbidden)
	req.ActorUID = "alice"
	req.ContributorUID = "alice"
	req.InitialVisibility = contract4spaceus.HistoryVisibilityShared
	require.ErrorIs(t, register(), contract4spaceus.ErrHistoryConflict)
	req.InitialVisibility = res.Visibility
	req.CreatedAt = now.Add(time.Second)
	require.ErrorIs(t, register(), contract4spaceus.ErrHistoryConflict)
	req.CreatedAt = now
	req.Kind = contract4spaceus.HistoryResourceKindComment
	require.ErrorIs(t, register(), contract4spaceus.ErrHistoryInvalidState)
	req.Kind = res.Kind
	original := h.svc.sourceParticipant
	h.svc.sourceParticipant = nil
	require.ErrorIs(t, register(), contract4spaceus.ErrHistoryStaleAuthority)
	_, err := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "alice"})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryStaleAuthority)
	err = runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := h.svc.SetItemVisibility(ctx, tx, contract4spaceus.SetHistoryVisibilityRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID, ActorUID: "alice", TargetVisibility: contract4spaceus.HistoryVisibilityShared})
		return err
	})
	require.Error(t, err)
	h.svc.sourceParticipant = original
	// Read also cross-checks the actual stored source's privacy, not only version.
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var src dalTestHistorySourceDbo
		rec := dalrecord.NewRecordWithData(h.sourceStore.sourceKey(h.spaceID, h.lineageID, res.ResourceID), &src)
		if err := tx.Get(ctx, rec); err != nil {
			return err
		}
		src.Visibility = contract4spaceus.HistoryVisibilityShared
		return tx.Set(ctx, rec)
	}))
	_, err = h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "alice", ResourceID: res.ResourceID})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryStaleAuthority)
}

func TestNativeHistoryR2_OriginalAccountAndRetainedLineage(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r2identity")
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("alice", "c_a", "ma", "ba", now, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	h.admitMemberAtomically("bob", "c_b", "mb", "bb", now, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	h.registerContribution("private_original", contract4spaceus.HistoryResourceKindCheckIn, "alice", now, contract4spaceus.HistoryVisibilityPrivate, "original private", nil)
	h.registerContribution("shared_original", contract4spaceus.HistoryResourceKindCheckIn, "alice", now, contract4spaceus.HistoryVisibilityShared, "original shared", nil)
	h.registerContribution("bob_private", contract4spaceus.HistoryResourceKindCheckIn, "bob", now, contract4spaceus.HistoryVisibilityPrivate, "bob secret", nil)
	oldLineage := h.lineageID
	// Recreate the Space, preserving retained history. Alice can select her old
	// lineage without becoming a member of the replacement Space.
	epoch, err := dbo4spaceus.NewSpaceLifecycleEpoch()
	require.NoError(t, err)
	lin, err := dbo4spaceus.NewSpaceLineageID()
	require.NoError(t, err)
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		s := dbo4spaceus.NewSpaceEntry(h.spaceID)
		if err := tx.Get(ctx, s.Record); err != nil {
			return err
		}
		s.Data.LineageID = lin
		s.Data.LifecycleEpoch = epoch
		s.Data.UserIDs = []string{h.reservedSystemUID}
		return tx.Set(ctx, s.Record)
	}))
	readReq := contract4spaceus.ReadHistoryRequest{SpaceID: h.spaceID, ExpectedLineageID: oldLineage, ViewerUID: "alice"}
	page, err := h.testReadHistory(context.Background(), db, readReq)
	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	require.Equal(t, "private_original", page.Items[0].ResourceID)
	require.Equal(t, "shared_original", page.Items[1].ResourceID)
	// Replace Alice's account record with the same UID and a genuinely new native
	// incarnation. Old ownership and admissions must not follow UID equality.
	fresh, err := dbo4userus.NewAccountContinuityID()
	require.NoError(t, err)
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		u := dbo4userus.NewUserEntry("alice")
		if err := tx.Get(ctx, u.Record); err != nil {
			return err
		}
		u.Data.AccountContinuityID = fresh
		u.Data.CreatedAt = now.Add(30 * 24 * time.Hour)
		return tx.Set(ctx, u.Record)
	}))
	_, err = h.testReadHistory(context.Background(), db, readReq)
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryForbidden)
	// Restore current Space lineage solely to exercise fresh admission against
	// old resources. Shared items older than the new window confer no authorship.
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		s := dbo4spaceus.NewSpaceEntry(h.spaceID)
		if err := tx.Get(ctx, s.Record); err != nil {
			return err
		}
		s.Data.LineageID = oldLineage
		return tx.Set(ctx, s.Record)
	}))
	// End the old pointer via the configured native lifecycle participant.
	h.departMemberAtomically("alice", "c_a", now.Add(30*24*time.Hour))
	h.admitMemberAtomically("alice", "c_new", "ma2", "ba2", now.Add(31*24*time.Hour), contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	page, err = h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "alice"})
	require.NoError(t, err)
	require.Empty(t, page.Items)
}

type invalidCleanupParticipant struct {
	contract4spaceus.HistorySourceParticipant
	mutation contract4spaceus.PreparedHistoryContentMutation
}

func (p invalidCleanupParticipant) PrepareDeleteResourceContentInTransaction(context.Context, dal.ReadwriteTransaction, coretypes.SpaceID, string, contract4spaceus.HistoryResource, int) (contract4spaceus.PreparedHistoryContentMutation, error) {
	return p.mutation, nil
}
func (p invalidCleanupParticipant) PrepareEraseContributorContentInTransaction(context.Context, dal.ReadwriteTransaction, coretypes.SpaceID, string, contract4spaceus.HistoryContributorErasureTarget, int) (contract4spaceus.PreparedHistoryContentMutation, error) {
	return p.mutation, nil
}
func TestNativeHistoryR2_CleanupExhaustionAndInvalidResults(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r2cleanup")
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	adm := h.admitMemberAtomically("alice", "c_a", "ma", "ba", now, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	res := h.registerContribution("delete", contract4spaceus.HistoryResourceKindCheckIn, "alice", now, contract4spaceus.HistoryVisibilityShared, "bytes", nil)
	source := h.svc.sourceParticipant
	for _, bad := range []contract4spaceus.PreparedHistoryContentMutation{nil, (*dalPreparedContentMutation)(nil), &dalPreparedContentMutation{remainingCopies: -1}} {
		h.svc.sourceParticipant = invalidCleanupParticipant{source, bad}
		err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := h.svc.DeleteHistoryResource(ctx, tx, contract4spaceus.DeleteHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID, ActorUID: "alice"})
			return err
		})
		require.ErrorIs(t, err, contract4spaceus.ErrHistoryErasureIncomplete)
		err = runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := h.svc.EraseHistoryContributor(ctx, tx, contract4spaceus.EraseHistoryContributorRequest{SpaceID: h.spaceID, ContributorUID: "alice", ActorUID: "alice"})
			return err
		})
		require.ErrorIs(t, err, contract4spaceus.ErrHistoryErasureIncomplete)
	}
	h.svc.sourceParticipant = source
	// More than one full scan page of closed/revoked rows precedes live rows.
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		records := make([]dalrecord.Record, 0, 830)
		for i := 0; i < 415; i++ {
			id := fmt.Sprintf("row_%04d", i)
			gs := contract4spaceus.HistoryGrantRevoked
			rs := contract4spaceus.HistoryRequestClosedDeparture
			if i >= 405 {
				gs = contract4spaceus.HistoryGrantActive
				rs = contract4spaceus.HistoryRequestOpen
			}
			records = append(records, dalrecord.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryGrantsCollection, id), &dbo4spaceus.HistoryGrantDbo{SpaceID: h.spaceID, LineageID: h.lineageID, GrantID: id, ScanKey: id, ContributorUID: "alice", ContributorAccountContinuityID: adm.ViewerAccountContinuityID, ViewerUID: "other", ViewerAdmissionID: adm.AdmissionID, Status: gs, AuthorityVersion: 1}))
			records = append(records, dalrecord.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryRequestsCollection, id), &dbo4spaceus.HistoryRequestDbo{SpaceID: h.spaceID, LineageID: h.lineageID, RequestID: id, OrderKey: id, ContributorUID: "alice", ContributorAccountContinuityID: adm.ViewerAccountContinuityID, ViewerUID: "other", ViewerAdmissionID: adm.AdmissionID, Status: rs, RequestedAt: now, ExpiresAt: now.Add(30 * 24 * time.Hour), AuthorityVersion: 1}))
		}
		return tx.SetMulti(ctx, records)
	}))
	complete := false
	revoked, closed := 0, 0
	for batch := 0; batch < 8 && !complete; batch++ {
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			out, err := h.svc.EraseHistoryContributor(ctx, tx, contract4spaceus.EraseHistoryContributorRequest{SpaceID: h.spaceID, ContributorUID: "alice", ActorUID: "alice", BatchLimit: 3, Now: now.Add(time.Hour)})
			if err != nil {
				return err
			}
			if batch == 0 {
				require.False(t, out.Complete)
			}
			complete = out.Complete
			revoked += out.RevokedGrantCount
			closed += out.ClosedRequestCount
			return nil
		}))
	}
	require.True(t, complete)
	require.Equal(t, 10, revoked)
	require.Equal(t, 10, closed)
	for i := 405; i < 415; i++ {
		id := fmt.Sprintf("row_%04d", i)
		var grant dbo4spaceus.HistoryGrantDbo
		require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryGrantsCollection, id), &grant)))
		require.Equal(t, contract4spaceus.HistoryGrantRevoked, grant.Status)
	}
}

type boundCleanupParticipant struct {
	contract4spaceus.HistorySourceParticipant
	ref, version string
	calls        int
}

func (p *boundCleanupParticipant) PrepareDeleteResourceContentInTransaction(ctx context.Context, tx dal.ReadwriteTransaction, s coretypes.SpaceID, l string, r contract4spaceus.HistoryResource, n int) (contract4spaceus.PreparedHistoryContentMutation, error) {
	if r.SourceRef != p.ref || r.SourceVersion != p.version {
		return nil, errors.New("cleanup lost original source binding")
	}
	p.calls++
	return p.HistorySourceParticipant.PrepareDeleteResourceContentInTransaction(ctx, tx, s, l, r, n)
}
func TestNativeHistoryR2_InterruptedCleanupAndPublicationBinding(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r2binding")
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("alice", "c_a", "ma", "ba", now, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	h.admitMemberAtomically("bob", "c_b", "mb", "bb", now, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	res := h.registerContribution("bound", contract4spaceus.HistoryResourceKindCheckIn, "alice", now, contract4spaceus.HistoryVisibilityShared, "bound bytes", nil)
	req := contract4spaceus.AuthorizeHistoryPublicationRequest{SpaceID: h.spaceID, ExpectedLineageID: h.lineageID, ExpectedLifecycleEpoch: h.lifecycleEpoch, AudienceMode: contract4spaceus.HistoryPublicationAudienceExplicitRecipients, RecipientUIDs: []string{"alice", "bob"}, Resources: []contract4spaceus.HistoryPublicationResourceExpectation{{ResourceID: res.ResourceID}}}
	err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := h.svc.AuthorizeHistoryPublication(ctx, tx, req)
		return err
	})
	require.Error(t, err)
	req.Resources[0] = contract4spaceus.HistoryPublicationResourceExpectation{ResourceID: res.ResourceID, ExpectedSourceRef: res.SourceRef, ExpectedSourceVersion: res.SourceVersion, ExpectedStorageGen: "gen_1", ExpectedAuthorityVersion: res.AuthorityVersion}
	var old contract4spaceus.HistoryPublicationProof
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		old, err = h.svc.AuthorizeHistoryPublication(ctx, tx, req)
		if err != nil {
			return err
		}
		return h.svc.VerifyHistoryPublicationInTransaction(ctx, tx, old, now)
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := h.svc.SetItemVisibility(ctx, tx, contract4spaceus.SetHistoryVisibilityRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID, ActorUID: "alice", TargetVisibility: contract4spaceus.HistoryVisibilityPrivate})
		return err
	}))
	err = runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return h.svc.VerifyHistoryPublicationInTransaction(ctx, tx, old, now)
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryStaleAuthority)
	err = runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := h.svc.AuthorizeHistoryPublication(ctx, tx, req)
		return err
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryStaleAuthority)
	// The current source version after visibility mutation is v2. Cleanup must
	// retain exactly that source and version through a stopped/restarted batch.
	h.seedDerivedCopy("copy1", res.ResourceID, "alice", "bob", "one")
	h.seedDerivedCopy("copy2", res.ResourceID, "alice", "alice", "two")
	participant := &boundCleanupParticipant{HistorySourceParticipant: h.sourceStore, ref: res.SourceRef, version: "v2"}
	h.svc.sourceParticipant = participant
	deleteReq := contract4spaceus.DeleteHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID, ActorUID: "alice", CleanupBatchLimit: 1}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out, err := h.svc.DeleteHistoryResource(ctx, tx, deleteReq)
		require.False(t, out.CleanupComplete)
		return err
	}))
	var cleanup dbo4spaceus.HistoryCleanupDbo
	cleanupKey := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryCleanupsCollection, dbo4spaceus.HistoryResourceCleanupID(res.ResourceID))
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(cleanupKey, &cleanup)))
	require.Equal(t, res.SourceRef, cleanup.OriginalSourceRef)
	require.Equal(t, "v2", cleanup.OriginalSourceVersion)
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out, err := h.svc.DeleteHistoryResource(ctx, tx, deleteReq)
		require.True(t, out.CleanupComplete)
		return err
	}))
	require.Equal(t, 2, participant.calls)
}
