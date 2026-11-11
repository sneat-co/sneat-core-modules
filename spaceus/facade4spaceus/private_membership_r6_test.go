package facade4spaceus

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
)

func TestHistoryR6PrivateAuthorityRefusesNativeCorruptionAndRoleDrift(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6private")
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", now, c.PrivateMembershipSubjectMember, []string{"member"})
	request := c.PrivateMembershipProofRequest{SpaceID: h.spaceID, ActorUID: "alice", ContactID: "c_alice", RequireLineage: true}
	auth := h.membershipAuth.(*PrivateMembershipProofAuthority)
	verify := func(t *testing.T, req c.PrivateMembershipProofRequest, authority *PrivateMembershipProofAuthority, want error) {
		t.Helper()
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			proof, err := authority.VerifyPrivateMembershipInSession(ctx, tx, req)
			if want == nil {
				require.NoError(t, err)
				require.True(t, proof.IsVerifiedByCore())
			} else {
				require.ErrorIs(t, err, want)
				require.False(t, proof.IsVerifiedByCore())
			}
			require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
			return nil
		}))
	}
	verify(t, request, auth, nil)
	var absent *PrivateMembershipProofAuthority
	verify(t, request, absent, c.ErrPrivateMembershipUnavailable)
	missing := request
	missing.ActorUID = "missing_user"
	verify(t, missing, auth, c.ErrPrivateMembershipForbidden)
	missing = request
	missing.SpaceID = "missing_space"
	verify(t, missing, auth, c.ErrPrivateMembershipForbidden)
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		bad := request
		bad.ExpectedParentSpaceID = "bad/parent"
		proof, err := auth.VerifyPrivateMembershipInSession(ctx, tx, bad)
		require.ErrorContains(t, err, "expectedParentSpaceID")
		require.False(t, proof.IsVerifiedByCore())
		return nil
	}))
	write := func(t *testing.T, record dalrecord.Record, raw bool) {
		t.Helper()
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			if raw {
				wire, err := json.Marshal(record.Data())
				require.NoError(t, err)
				var data map[string]any
				require.NoError(t, json.Unmarshal(wire, &data))
				return tx.Set(ctx, dalrecord.NewRecordWithData(record.Key(), &data))
			}
			return tx.Set(ctx, record)
		}))
	}
	user := dbo4userus.NewUserEntry("alice")
	require.NoError(t, db.Get(context.Background(), user.Record))
	space := dbo4spaceus.NewSpaceEntry(h.spaceID)
	require.NoError(t, db.Get(context.Background(), space.Record))
	invalidCreator := *space.Data
	invalidCreator.CreatedByAccountContinuityID = "bad"
	require.ErrorContains(t, invalidCreator.Validate(), "createdByAccountContinuityId")
	for _, tc := range []struct {
		name   string
		change func(*dbo4userus.UserDbo)
		raw    bool
		want   error
	}{
		{"bad_incarnation", func(v *dbo4userus.UserDbo) { v.AccountContinuityID = "bad" }, true, c.ErrPrivateMembershipUnavailable},
		{"legacy_incarnation", func(v *dbo4userus.UserDbo) { v.AccountContinuityID = "" }, false, c.ErrPrivateMembershipUnavailable},
		{"hot_brief", func(v *dbo4userus.UserDbo) {
			v.SetSpaceBrief(h.spaceID, &dbo4userus.UserSpaceBrief{SpaceBrief: space.Data.SpaceBrief, UserContactID: "c_alice", Roles: []string{"member"}})
		}, false, c.ErrPrivateMembershipAmbiguous},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := dbo4userus.NewUserEntry("alice")
			require.NoError(t, db.Get(context.Background(), changed.Record))
			tc.change(changed.Data)
			write(t, changed.Record, tc.raw)
			verify(t, request, auth, tc.want)
			write(t, user.Record, false)
		})
	}
	for _, tc := range []struct {
		name   string
		change func(*dbo4spaceus.SpaceDbo)
		raw    bool
		want   error
	}{
		{"invalid_epoch", func(v *dbo4spaceus.SpaceDbo) { v.LifecycleEpoch = "bad" }, true, c.ErrPrivateMembershipUnavailable},
		{"no_gate", func(v *dbo4spaceus.SpaceDbo) { v.InviteGate = "" }, false, c.ErrPrivateMembershipForbidden},
		{"archived", func(v *dbo4spaceus.SpaceDbo) { v.Status = dbmodels.StatusArchived }, false, c.ErrPrivateMembershipForbidden},
		{"deleted", func(v *dbo4spaceus.SpaceDbo) { v.Status = dbmodels.StatusDeleted }, false, c.ErrPrivateMembershipForbidden},
		{"no_epoch", func(v *dbo4spaceus.SpaceDbo) { v.LifecycleEpoch = "" }, false, c.ErrChildSpaceLifecycleUnavailable},
		{"no_lineage", func(v *dbo4spaceus.SpaceDbo) { v.LineageID = "" }, false, c.ErrSpaceLineageUnavailable},
		{"not_member", func(v *dbo4spaceus.SpaceDbo) { v.UserIDs = []string{h.reservedSystemUID} }, false, c.ErrPrivateMembershipForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := dbo4spaceus.NewSpaceEntry(h.spaceID)
			require.NoError(t, db.Get(context.Background(), changed.Record))
			tc.change(changed.Data)
			write(t, changed.Record, tc.raw)
			verify(t, request, auth, tc.want)
			write(t, space.Record, false)
		})
	}
	contactKey := dbo4spaceus.NewSpaceModuleItemKey(h.spaceID, "contactus", "contacts", "c_alice")
	var original briefs4contactus.ContactBase
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(contactKey, &original)))
	for _, tc := range []struct {
		name   string
		change func(*briefs4contactus.ContactBase)
		want   error
	}{
		{"other_actor", func(v *briefs4contactus.ContactBase) { v.UserID = "other" }, c.ErrPrivateMembershipForbidden},
		{"inactive", func(v *briefs4contactus.ContactBase) { v.Status = dbmodels.StatusArchived }, c.ErrPrivateMembershipForbidden},
		{"no_generation", func(v *briefs4contactus.ContactBase) { v.MembershipGeneration = "" }, c.ErrPrivateMembershipUnavailable},
		{"no_member_role", func(v *briefs4contactus.ContactBase) { v.Roles = []string{"mentor"} }, c.ErrPrivateMembershipForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := original
			tc.change(&changed)
			write(t, dalrecord.NewRecordWithData(contactKey, &changed), false)
			verify(t, request, auth, tc.want)
			write(t, dalrecord.NewRecordWithData(contactKey, &original), false)
		})
	}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Delete(ctx, contactKey) }))
	verify(t, request, auth, c.ErrPrivateMembershipForbidden)
	write(t, dalrecord.NewRecordWithData(contactKey, &original), false)
	for _, roles := range [][]string{{"mentor"}, {"member", "mentor"}, {"member", "member"}} {
		copy := *auth
		copy.cfg.ReciprocalReader = historyR4ReciprocalReader{PrivateMembershipReciprocalReader: h.membershipStore, change: func(v *c.PrivateMembershipReciprocalSnapshot) { v.Roles = roles }}
		verify(t, request, &copy, c.ErrPrivateMembershipStaleGeneration)
	}
	verify(t, request, auth, nil)
	h.admitMemberAtomically("mentor", "c_mentor", "mm", "bm", now, c.PrivateMembershipSubjectRoleHolder, []string{"mentor"})
	roleRequest := c.PrivateMembershipProofRequest{SpaceID: h.spaceID, ActorUID: "mentor", ContactID: "c_mentor", SubjectKind: c.PrivateMembershipSubjectRoleHolder, RequiredRole: "mentor", RequireLineage: true}
	verify(t, roleRequest, auth, nil)
	mentorKey := dbo4spaceus.NewSpaceModuleItemKey(h.spaceID, "contactus", "contacts", "c_mentor")
	var mentor briefs4contactus.ContactBase
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(mentorKey, &mentor)))
	for _, roles := range [][]string{{"member", "mentor"}, {"owner"}} {
		changed := mentor
		changed.Roles = roles
		write(t, dalrecord.NewRecordWithData(mentorKey, &changed), false)
		want := c.ErrPrivateMembershipForbidden
		if len(roles) == 2 {
			want = c.ErrPrivateMembershipAmbiguous
		}
		verify(t, roleRequest, auth, want)
	}
	write(t, dalrecord.NewRecordWithData(mentorKey, &mentor), false)
	verify(t, roleRequest, auth, nil)
}

type historyR6MalformedContactReader struct {
	c.PrivateContactContinuityReader
}

func (p historyR6MalformedContactReader) ReadContactContinuityInSession(ctx context.Context, tx dal.ReadTransaction, space coretypes.SpaceID, uid, _ string) (c.PrivateContactGenerationSnapshot, error) {
	snap, err := p.PrivateContactContinuityReader.ReadContactContinuityInSession(ctx, tx, space, uid, "")
	if err == nil {
		snap.ContactID = "bad/contact"
	}
	return snap, err
}
func TestHistoryR6PrivateAuthorityRejectsDuplicateMembersAndMalformedParticipantKeys(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6privkeys")
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", time.Now().UTC(), c.PrivateMembershipSubjectMember, []string{"member"})
	base := h.membershipAuth.(*PrivateMembershipProofAuthority)
	req := c.PrivateMembershipProofRequest{SpaceID: h.spaceID, ActorUID: "alice", RequireLineage: true}
	space := dbo4spaceus.NewSpaceEntry(h.spaceID)
	require.NoError(t, db.Get(context.Background(), space.Record))
	space.Data.UserIDs = append(space.Data.UserIDs, "alice")
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, space.Record) }))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		proof, err := base.VerifyPrivateMembershipInSession(ctx, tx, req)
		require.ErrorIs(t, err, c.ErrPrivateMembershipAmbiguous)
		require.False(t, proof.IsVerifiedByCore())
		return nil
	}))
	space.Data.UserIDs = space.Data.UserIDs[:len(space.Data.UserIDs)-1]
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, space.Record) }))
	auth := *base
	auth.cfg.ContactContinuityReader = historyR6MalformedContactReader{h.membershipStore}
	auth.cfg.ReciprocalReader = historyR4ReciprocalReader{PrivateMembershipReciprocalReader: h.membershipStore, change: func(v *c.PrivateMembershipReciprocalSnapshot) { v.ContactID = "bad/contact" }}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		proof, err := auth.VerifyPrivateMembershipInSession(ctx, tx, req)
		require.ErrorIs(t, err, c.ErrPrivateMembershipUnavailable)
		require.False(t, proof.IsVerifiedByCore())
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
}
