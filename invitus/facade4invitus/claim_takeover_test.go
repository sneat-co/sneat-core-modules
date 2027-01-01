package facade4invitus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
	"github.com/strongo/validation"
	"go.uber.org/mock/gomock"
)

// The B1 cast. An ordinary member of the space mints a link invite naming the
// SPACE OWNER'S contact, then claims it from a second account.
const (
	takeoverSpaceID       = coretypes.SpaceID("venue1")
	takeoverOwnerUID      = "legit-owner-uid"
	takeoverOwnerContact  = "ownercontact"
	takeoverAttackerUID   = "attacker-uid"
	takeoverSecondAcctUID = "attacker-second-account-uid"
	takeoverInviteID      = "takeoverinvite1"
	takeoverPin           = "1234"
)

// newTakeoverSession builds a space whose owner contact is ALREADY BOUND to the
// legitimate owner and carries the "owner" role.
func newTakeoverSession(ownerBound bool) *fakeClaimSession {
	space := dbo4spaceus.NewSpaceEntryWithDbo(takeoverSpaceID, &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:   coretypes.SpaceTypeGroup,
			Title:  "A venue",
			Status: dbmodels.StatusActive,
		},
	})
	ownerBrief := &briefs4contactus.ContactBrief{
		Title:      "Legit Owner",
		Names:      &person.NameFields{FirstName: "Legit"},
		RolesField: with.RolesField{Roles: []string{const4contactus.SpaceMemberRoleMember, const4contactus.SpaceMemberRoleOwner}},
	}
	if ownerBound {
		ownerBrief.UserID = takeoverOwnerUID
	}
	session := &fakeClaimSession{
		fakeSpaceContactsSession: fakeSpaceContactsSession{space: space},
	}
	session.seedContact(takeoverOwnerContact, ownerBrief)
	// The attacker is an ordinary member; they are the invite's author.
	session.seedContact("attackercontact", &briefs4contactus.ContactBrief{
		Title:      "Attacker",
		WithUserID: dbmodels.WithUserID{UserID: takeoverAttackerUID},
		RolesField: with.RolesField{Roles: []string{const4contactus.SpaceMemberRoleMember}},
	})
	return session
}

func takeoverInvite() *dbo4invitus.InviteDbo {
	invite := &dbo4invitus.InviteDbo{
		Status:           dbo4invitus.InviteStatusPending,
		Pin:              takeoverPin,
		SpaceID:          takeoverSpaceID,
		ToSpaceContactID: briefs4contactus.GetFullContactID(takeoverSpaceID, takeoverOwnerContact),
		// NOTE: memberRole is deliberately EMPTY. Every guard #189 added keys
		// off memberRole, so this exploit walks straight past all of them.
		MemberRole: "",
		FromUserID: takeoverAttackerUID,
		Roles:      []string{"contributor"},
	}
	invite.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}
	invite.CreatedAt = time.Now()
	invite.Type = dbo4invitus.InviteTypePersonal
	invite.Channel = "link"
	// A link invite is composed, not sent, so it carries no delivery address.
	invite.ComposeOnly = true
	invite.From = dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{
		UserID: takeoverAttackerUID, ContactID: "attackercontact", Title: "Attacker",
	}}
	invite.To = &dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{
		ContactID: takeoverOwnerContact, Channel: "link", Title: "Legit Owner",
	}}
	return invite
}

func runTakeoverClaim(t *testing.T, session *fakeClaimSession, claimantUID string) error {
	t.Helper()
	ctrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(ctrl)
	// Serve a VALID pre-existing user record for the claimant, so the claim can
	// run to completion and the test observes the authorisation outcome rather
	// than tripping over user-record construction.
	tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, rec dalrecord.Record) error {
			if u, ok := rec.Data().(*dbo4userus.UserDbo); ok {
				u.Type = briefs4contactus.ContactTypePerson
				u.Gender = dbmodels.GenderUnknown
				u.AgeGroup = dbmodels.AgeGroupAdult
				u.Names = &person.NameFields{FirstName: "Claimant"}
				u.Status = dbmodels.StatusActive
				u.CountryID = with.UnknownCountryID
				u.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}
				rec.SetError(nil)
				return nil
			}
			rec.SetError(dalrecord.ErrRecordNotFound)
			return dalrecord.ErrRecordNotFound
		}).AnyTimes()
	tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	tx.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	prevAccess := contactusAccess
	t.Cleanup(func() { RegisterContactusAccess(prevAccess) })
	RegisterContactusAccess(&fakeClaimContactusAccess{tx: tx, session: session})

	ctx := facade.NewContextWithUserID(context.Background(), claimantUID)
	_, err := ClaimPersonalInvite(ctx, ClaimPersonalInviteRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: takeoverSpaceID},
		ClaimInviteRequest: ClaimInviteRequest{
			Operation:    InviteClaimOperationAccept,
			RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
			InviteRequest: InviteRequest{
				InviteID: takeoverInviteID,
				Pin:      takeoverPin,
			},
		},
	})
	return err
}

// TestClaimMustNotTakeOverAnAlreadyBoundContact is B1 (CRITICAL).
//
// updateContactusSpaceRecord re-binds the claimant's uid onto whatever contact
// the invite names, and PRESERVES that contact's existing roles. Nothing on the
// path requires the target contact to be unbound, and neither the creation-side
// cap nor the claim-side re-check looks at the target contact's roles -- both
// only inspect the invite's MemberRole, which this exploit leaves EMPTY.
//
// So: an ordinary member mints a link invite naming the OWNER'S contact (the
// mint path only requires that contact to exist), gets back the id and pin, and
// claims it from a second account. That account inherits the owner contact --
// roles and all -- and the legitimate owner is de-linked from their own contact.
//
// That is verbatim the escalation the role cap says it exists to prevent.
// contactus's own ensureSpaceMemberTx:105-114 guards exactly these conditions.
func TestClaimMustNotTakeOverAnAlreadyBoundContact(t *testing.T) {
	session := newTakeoverSession(true)
	session.storedInvite = takeoverInvite()

	err := runTakeoverClaim(t, session, takeoverSecondAcctUID)

	require.Error(t, err,
		"BUG (B1): a claim took over the space owner's contact, which is already bound to another user")
	assert.ErrorIs(t, err, facade.ErrForbidden)

	ownerBrief := session.Contacts()[takeoverOwnerContact]
	require.NotNil(t, ownerBrief)
	assert.Equal(t, takeoverOwnerUID, ownerBrief.UserID,
		"the legitimate owner must still be bound to their own contact")
	assert.NotContains(t, session.SpaceModuleUserIDs(), takeoverSecondAcctUID,
		"the claimant must not have been added to the space module userIDs")
}

// TestClaimMustNotInheritElevatedRolesFromAnUnboundContact is the other half of
// B1: the already-bound guard alone is not enough.
//
// If the target contact is elevated but NOT yet bound to anyone -- an owner
// contact created for someone who has not joined yet -- the bound-check does not
// fire, and the claimant still inherits `owner` because AddRole preserves the
// contact's existing roles. The RESULTING role set must be capped by the
// inviter's authority, not just the granted role.
func TestClaimMustNotInheritElevatedRolesFromAnUnboundContact(t *testing.T) {
	session := newTakeoverSession(false) // owner contact exists but is unbound
	session.storedInvite = takeoverInvite()

	err := runTakeoverClaim(t, session, takeoverSecondAcctUID)

	require.Error(t, err,
		"BUG (B1): a claim inherited the target contact's `owner` role from an invite that granted nothing")
	assert.ErrorIs(t, err, facade.ErrForbidden)
	assert.NotContains(t, session.SpaceModuleUserIDs(), takeoverSecondAcctUID)
}

// TestClaimOntoAnOrdinaryUnboundContactStillWorks is the compatibility control:
// the ordinary invite flow -- an unbound, non-elevated contact -- must keep
// working exactly as before.
func TestClaimOntoAnOrdinaryUnboundContactStillWorks(t *testing.T) {
	session := newTakeoverSession(false)
	// Downgrade the target contact to an ordinary invitee.
	session.Contacts()[takeoverOwnerContact].Roles = nil
	session.storedInvite = takeoverInvite()

	err := runTakeoverClaim(t, session, takeoverSecondAcctUID)
	require.NoError(t, err, "the ordinary invite flow must be unaffected")
	assert.Equal(t, takeoverSecondAcctUID, session.Contacts()[takeoverOwnerContact].UserID,
		"the invitee should be bound to the contact the invite named")
}

// TestClaimByTheSameUserIsIdempotent guards against the bound-check breaking a
// legitimate re-claim by the user already bound to that contact.
func TestClaimByTheSameUserIsIdempotent(t *testing.T) {
	session := newTakeoverSession(true)
	session.Contacts()[takeoverOwnerContact].Roles = nil
	session.storedInvite = takeoverInvite()

	err := runTakeoverClaim(t, session, takeoverOwnerUID) // same uid already bound
	require.NoError(t, err, "the already-bound user re-claiming their own contact must not be refused")
}

// TestMassInviteIsNotClaimableAsPersonal is B2 (HIGH).
//
// The type gate added by #189 is CREATION-side only. ClaimPersonalInvite never
// looks at invite.Data.Type, and validatePersonalInviteClaimTarget checks only
// To != nil, SpaceID and the ToSpaceContactID consistency -- all attacker-chosen.
// sneat-go's own sportius adapter checks the type on its claim path
// (invitations.go:203); the core claim path is the outlier.
//
// ⚠ FIXTURE CORRECTION. This test used to forge its mass invite by flipping Type
// on the personal fixture while LEAVING `To` SET. InviteBase.Validate refuses
// exactly that shape, so the record could never be stored -- meaning this test
// asserted a gate against data that cannot exist, while the shape that CAN exist
// (To == nil) panicked before ever reaching it. It now uses the storable shape;
// TestClaimingAStoredMassInviteDoesNotPanic covers the ordering that made the
// difference, and TestStorableMassInviteFixtureIsActuallyStorable stops the
// unstorable shape coming back.
func TestMassInviteIsNotClaimableAsPersonal(t *testing.T) {
	session := newTakeoverSession(false)
	session.Contacts()[takeoverOwnerContact].Roles = nil
	session.storedInvite = storableMassInvite() // a shape the database would accept

	err := runTakeoverClaim(t, session, takeoverSecondAcctUID)
	require.Error(t, err,
		"BUG (B2): a mass invite was claimed through the PERSONAL claim path")

	// The refusal must be a TYPE refusal taken BEFORE the claim mutates
	// anything. Pre-fix the claim ran to completion and was only stopped by
	// InviteBase.Validate at write-back -- i.e. by transaction rollback, after
	// updateContactusSpaceRecord had already bound the uid onto the contact.
	// Relying on a late validation error is not a gate.
	assert.True(t, validation.IsBadRequestError(err),
		"the answer is the one for an invite that does not exist")
	assert.Empty(t, session.Contacts()[takeoverOwnerContact].UserID,
		"the claim must be refused before the target contact is bound")
	assert.NotContains(t, session.SpaceModuleUserIDs(), takeoverSecondAcctUID)
}

// TestInviteDboValidateRejectsToSpaceContactIDOnMassInvite probes the storage
// side of B2 empirically. InviteBase.Validate already refuses `to` on a mass
// invite; this asserts the sibling field is refused too, so a mass record can
// never carry personal-claim proof.
func TestInviteDboValidateRejectsToSpaceContactIDOnMassInvite(t *testing.T) {
	invite := validMassInvite(takeoverSpaceID)
	// Without this the fixture fails validation on an unrelated missing field
	// and the test would pass for the wrong reason.
	invite.Created.Client = remoteClientInfo()
	require.NoError(t, invite.Validate(), "precondition: the fixture is otherwise valid")

	invite.ToSpaceContactID = briefs4contactus.GetFullContactID(takeoverSpaceID, takeoverOwnerContact)
	err := invite.Validate()
	require.Error(t, err,
		"BUG (B2): a mass invite was allowed to carry toSpaceContactID, the personal claim path's target proof")
}

var _ = dal.ReadwriteTransaction(nil)

// TestClaimMustNotInheritContributorFromUnboundContact is R2.4: D4's drift
// reappearing on the CLAIM path.
//
// As of v0.67.0 `contributor` is authority-conferring for direct writes -- it
// makes canManageMembership true, and EnsureSpaceMember honours request.Owner.
// But validateClaimedMemberRoleStillGrantable short-circuited on
// IsElevatedSpaceMemberRole, the NARROW table, and the union cap loops through
// it. So a contributor sitting in the resulting role set was never checked
// against the inviter's authority.
//
// The chain needs no elevated role anywhere and no memberRole at all:
//
//  1. an owner pre-creates an UNBOUND contact carrying `contributor` -- an
//     entirely normal shape, a staff or coach contact made before that person
//     joins;
//  2. an ORDINARY member mints create_invite_for_member at it with memberRole
//     omitted (the mint path still only requires the contact to exist);
//  3. they claim from a second account: the bound-check passes because the
//     contact is unbound, and the union cap passes because contributor is not
//     "elevated";
//  4. that account now holds contributor, i.e. membership management, and can
//     mint owners through EnsureSpaceMember.
//
// The fix is to consult the same AuthorityConferringSpaceMemberRoles table the
// direct-write gate uses, so the two surfaces cannot disagree about what
// confers authority. An owner inviting onto a contributor contact still passes
// (an owner is a grantor); a contributor inviting onto another contributor
// contact is refused, which is correct -- ElevatedRoleGrantors deliberately
// excludes contributor.
func TestClaimMustNotInheritContributorFromUnboundContact(t *testing.T) {
	session := newTakeoverSession(false) // target contact exists but is UNBOUND
	// A staff contact carrying only `contributor` -- no elevated role anywhere.
	session.Contacts()[takeoverOwnerContact].Roles = []string{const4contactus.SpaceMemberRoleContributor}
	session.storedInvite = takeoverInvite() // minted by an ordinary member, memberRole ""

	err := runTakeoverClaim(t, session, takeoverSecondAcctUID)

	require.Error(t, err,
		"BUG (R2.4): an ordinary member's invite conferred `contributor` -- membership management -- "+
			"on a second account, because the claim-side union cap consulted the narrow elevated table")
	assert.ErrorIs(t, err, facade.ErrForbidden)
	assert.NotContains(t, session.SpaceModuleUserIDs(), takeoverSecondAcctUID)
}

// TestClaimOntoAContributorContactIsAllowedForAnElevatedInviter is the
// compatibility half of R2.4: tightening the union cap must not break a
// legitimate owner staffing their space.
func TestClaimOntoAContributorContactIsAllowedForAnElevatedInviter(t *testing.T) {
	session := newTakeoverSession(false)
	session.Contacts()[takeoverOwnerContact].Roles = []string{const4contactus.SpaceMemberRoleContributor}
	// Same invite, but minted by someone who currently holds owner.
	session.seedContact("ownerinvitercontact", &briefs4contactus.ContactBrief{
		Title:      "Owner Inviter",
		WithUserID: dbmodels.WithUserID{UserID: "owner-inviter-uid"},
		RolesField: with.RolesField{Roles: []string{
			const4contactus.SpaceMemberRoleMember, const4contactus.SpaceMemberRoleOwner}},
	})
	invite := takeoverInvite()
	invite.FromUserID = "owner-inviter-uid"
	invite.From.UserID = "owner-inviter-uid"
	session.storedInvite = invite

	require.NoError(t, runTakeoverClaim(t, session, takeoverSecondAcctUID),
		"an owner may still invite someone onto a contributor contact")
}

// TestClaimMustNotTakeOverABoundOrdinaryContact tests the bound-check IN
// ISOLATION (R2.4b).
//
// TestClaimMustNotTakeOverAnAlreadyBoundContact is over-determined: its target
// contact is both BOUND and carries `owner`, so the role-set cap catches it too
// and reverting either guard alone leaves that test green. This fixture can
// only be caught by the bound-check -- a colleague's contact bound to them and
// carrying nothing but ordinary roles. Taking it over is identity hijack with
// no role escalation at all, and it must still be refused.
func TestClaimMustNotTakeOverABoundOrdinaryContact(t *testing.T) {
	session := newTakeoverSession(false)
	// A colleague: bound to a real user, ordinary roles only.
	colleague := session.Contacts()[takeoverOwnerContact]
	colleague.UserID = "colleague-uid"
	colleague.Roles = []string{const4contactus.SpaceMemberRoleMember}
	session.storedInvite = takeoverInvite()

	err := runTakeoverClaim(t, session, takeoverSecondAcctUID)

	require.Error(t, err,
		"BUG (R2.4b): a colleague's bound contact was taken over -- identity hijack, "+
			"caught by the bound-check alone since no role here is elevated")
	assert.ErrorIs(t, err, facade.ErrForbidden)
	assert.Equal(t, "colleague-uid", session.Contacts()[takeoverOwnerContact].UserID,
		"the colleague must still be bound to their own contact")
	assert.NotContains(t, session.SpaceModuleUserIDs(), takeoverSecondAcctUID)
}

// storableMassInvite builds a mass invite in the ONLY shape that can actually
// exist in the database.
//
// This distinction is the whole point of the test below.
// TestMassInviteIsNotClaimableAsPersonal used to forge its mass invite by
// flipping Type on a personal fixture while LEAVING To SET -- and
// InviteBase.Validate refuses exactly that ("mass invite can not have 'to'
// value for now"). So that record could never be written, and the type gate it
// appeared to confirm never ran against real data. A real mass invite has
// To == nil, and that is the shape that reached the nil dereference.
func storableMassInvite() *dbo4invitus.InviteDbo {
	invite := &dbo4invitus.InviteDbo{
		Status:     dbo4invitus.InviteStatusPending,
		Pin:        takeoverPin,
		SpaceID:    takeoverSpaceID,
		FromUserID: takeoverAttackerUID,
		Roles:      []string{"contributor"},
		Address:    "mass@example.com",
	}
	invite.Type = dbo4invitus.InviteTypeMass
	invite.Channel = "email"
	invite.To = nil // <- what makes it storable, and what made the claim panic
	invite.From = dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{
		UserID: takeoverAttackerUID, ContactID: "attackercontact", Title: "Attacker",
	}}
	invite.Created.Client = remoteClientInfo()
	invite.CreatedAt = time.Now()
	return invite
}

// TestStorableMassInviteFixtureIsActuallyStorable guards the fixture itself.
//
// Without this, a future edit could quietly reintroduce the unstorable shape and
// the claim test would go back to certifying a gate against data that cannot
// exist. It also pins the DTO rule that makes To == nil the only real mass
// shape.
func TestStorableMassInviteFixtureIsActuallyStorable(t *testing.T) {
	require.NoError(t, storableMassInvite().Validate(),
		"the mass fixture must be a shape the database would actually accept")

	unstorable := storableMassInvite()
	unstorable.To = &dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{
		ContactID: takeoverOwnerContact, Channel: "email", Address: "x@example.com",
	}}
	require.Error(t, unstorable.Validate(),
		"a mass invite carrying `to` is refused by InviteBase.Validate -- which is why a "+
			"fixture in that shape certifies nothing about real stored data")
}

// TestClaimingAStoredMassInviteDoesNotPanic is the reviewer's round-3 finding.
//
// getPersonalInviteRecords dereferences invite.Data.To.ContactID
// (get_personal_invite.go) and is called BEFORE the type gate that lives inside
// validatePersonalInviteClaimProof. A real stored mass invite has To == nil, so
// that dereference panics and the route answers 500.
//
// The preconditions are close to nil: any authenticated user, any spaceID, and
// a mass-invite id. No pin is needed, because the claim runs under
// facade.SpaceAccessAuthorizedByCaller, which deliberately bypasses the
// membership gate so a not-yet-member can claim. Nothing is mutated -- the
// panic happens before any write -- but it is a reliable crash oracle, and it
// is reachable at the currently deployed pins.
//
// The fix is ordering: refuse a non-personal invite before anything touches To.
func TestClaimingAStoredMassInviteDoesNotPanic(t *testing.T) {
	session := newTakeoverSession(false)
	session.Contacts()[takeoverOwnerContact].Roles = nil
	session.storedInvite = storableMassInvite()

	var err error
	require.NotPanics(t, func() {
		err = runTakeoverClaim(t, session, takeoverSecondAcctUID)
	}, "BUG: claiming a REAL stored mass invite panicked -- To is nil on every mass "+
		"invite, and it is dereferenced before the type gate runs")

	require.Error(t, err, "a mass invite must not be claimable through the personal path")
	assert.True(t, validation.IsBadRequestError(err),
		"the answer is the one for an invite that does not exist")
	assert.NotContains(t, session.SpaceModuleUserIDs(), takeoverSecondAcctUID,
		"and nothing may be mutated")
}
