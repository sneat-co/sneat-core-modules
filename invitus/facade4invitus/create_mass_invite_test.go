package facade4invitus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

// massInviteAccess is a ContactusAccess double for the mass-invite path. Its
// RunSpaceContactsTx mirrors the real one's security-relevant behaviour: it
// only admits a caller who has a contact brief in the space (standing in for
// dal4spaceus.authorizeSpaceAccess), and exposes that brief's roles.
type massInviteAccess struct {
	fakeContactusAccess
	db          dal.DB
	spaceID     coretypes.SpaceID
	callerUID   string
	callerRoles []const4contactus.SpaceMemberRole
	// spaceInviteGate is the Space's dbo4spaceus.SpaceDbo.InviteGate.
	spaceInviteGate string
	// ran records that the worker actually executed (i.e. the request got past
	// request validation and reached the space transaction).
	ran bool
}

func (a *massInviteAccess) RunSpaceContactsTx(
	ctx facade.ContextWithUser,
	request dto4spaceus.SpaceRequest,
	worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session SpaceContactsSession) error,
) error {
	if err := request.Validate(); err != nil {
		return err
	}
	// Membership gate: a caller with no contact brief in THIS space never gets
	// a transaction at all.
	if request.SpaceID != a.spaceID {
		return facade.ErrForbidden
	}
	space := dbo4spaceus.NewSpaceEntryWithDbo(request.SpaceID, &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeGroup, Title: "A venue"},
		InviteGate: a.spaceInviteGate,
	})
	session := &fakeSpaceContactsSession{space: space}
	if a.callerUID != "" {
		session.seedContact("caller-contact", &briefs4contactus.ContactBrief{
			WithUserID: dbmodels.WithUserID{UserID: a.callerUID},
			RolesField: with.RolesField{Roles: a.callerRoles},
			Names:      &person.NameFields{FirstName: "Caller"},
		})
	}
	a.ran = true
	return a.db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return worker(facade.NewContextWithUser(txCtx, ctx.User()), tx, session)
	})
}

func validMassInvite(spaceID coretypes.SpaceID) dbo4invitus.InviteDbo {
	var invite dbo4invitus.InviteDbo
	invite.Type = dbo4invitus.InviteTypeMass
	invite.Channel = "email"
	invite.Status = dbo4invitus.InviteStatusPending
	invite.Pin = "1234"
	invite.SpaceID = spaceID
	invite.Roles = []string{"contributor"}
	invite.Address = "to.test.user@example.com"
	invite.CreatedAt = time.Now()
	invite.From = dbo4invitus.InviteFrom{
		InviteContact: dbo4invitus.InviteContact{
			UserID:    "inviter-uid",
			ContactID: "from-contact",
			Title:     "From Contact",
		},
	}
	invite.FromUserID = "inviter-uid"
	return invite
}

// personalProbeInvite is the body shape the adversarial review confirmed the
// OLD CreateMassInviteRequest.Validate() accepted: a fully-formed PERSONAL
// invite (which is why it carries To/ToSpaceContactID, unlike a mass invite)
// posted to the mass-invite endpoint.
func personalProbeInvite(spaceID coretypes.SpaceID) dbo4invitus.InviteDbo {
	invite := validMassInvite(spaceID)
	invite.Type = dbo4invitus.InviteTypePersonal
	invite.To = &dbo4invitus.InviteTo{
		InviteContact: dbo4invitus.InviteContact{
			Title:     "To Contact",
			ContactID: "to-contact",
			Channel:   "email",
			Address:   "to.test.user@example.com",
		},
	}
	invite.ToSpaceContactID = briefs4contactus.GetFullContactID(spaceID, "to-contact")
	return invite
}

func newMassInviteService(a *massInviteAccess) *Service {
	return NewService(a.db, WithContactusAccess(a))
}

func remoteClientInfo() dbmodels.RemoteClientInfo {
	return dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}
}

// TestCreateMassInviteRefusesNonMassInviteBody is the CRITICAL regression.
//
// POST /v0/invites/create_mass_invite takes an entire dbo4invitus.InviteDbo
// verbatim from the body and used to insert it unchanged, with NO space
// membership check, NO role cap and NO fromUserID check -- into the very same
// "invites" collection that ClaimPersonalInvite reads from.
//
// Nothing forced type:"mass". This is the exact probe shape an adversarial
// review confirmed was ACCEPTED:
//
//	type=personal spaceID=victimspace memberRole="owner" fromUserID=attacker-uid
//
// Claimed afterwards, it granted the claimant "owner" plus membership of
// space.userIDs -- full subtree read. It also escaped PR #186's containment
// entirely: a "customer", deliberately kept out of space.userIDs, still had a
// spaceID and a contactID, which was all this endpoint required.
func TestCreateMassInviteRefusesNonMassInviteBody(t *testing.T) {
	const spaceID = coretypes.SpaceID("victimspace")

	probe := personalProbeInvite(spaceID)
	probe.MemberRole = const4contactus.SpaceMemberRoleOwner
	probe.FromUserID = "attacker-uid"
	probe.From.UserID = "attacker-uid"

	access := &massInviteAccess{
		db:          sneatcoretesting.NewMemoryDB(),
		spaceID:     spaceID,
		callerUID:   "attacker-uid",
		callerRoles: []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleCustomer},
	}
	service := newMassInviteService(access)
	ctx := facade.NewContextWithUserID(context.Background(), "attacker-uid")

	_, err := service.CreateMassInvite(ctx, CreateMassInviteRequest{Invite: probe}, remoteClientInfo)
	require.Error(t, err, "a personal-shaped body must not be mintable through the mass-invite endpoint")
	assert.Contains(t, err.Error(), "mass invites only")
	assert.False(t, access.ran, "the request must be refused before it reaches a space transaction")

	// The type gate must carry this on its own. A personal-shaped body that
	// asks for NO elevated role would sail past the role cap, so if the type
	// check were removed this request would be written as a claimable personal
	// invite into a space the caller merely belongs to. This case is what
	// isolates the gate from the cap.
	plain := personalProbeInvite(spaceID)
	access.ran = false
	_, err = service.CreateMassInvite(ctx, CreateMassInviteRequest{Invite: plain}, remoteClientInfo)
	require.Error(t, err, "a personal-shaped body must be refused even when it grants no elevated role")
	assert.Contains(t, err.Error(), "mass invites only",
		"the TYPE gate must be what refuses it -- the role cap would let this one through")
	assert.False(t, access.ran, "the request must be refused before it reaches a space transaction")

	// Every non-mass type is refused, not just "personal".
	for _, badType := range []dbo4invitus.InviteType{
		dbo4invitus.InviteTypePersonal,
		dbo4invitus.InviteTypePrivate,
		"",
		"anything-else",
	} {
		invite := validMassInvite(spaceID)
		invite.Type = badType
		_, err := service.CreateMassInvite(ctx, CreateMassInviteRequest{Invite: invite}, remoteClientInfo)
		require.Error(t, err, "type %q must be refused", badType)
	}
}

// TestCreateMassInviteOverwritesServerOwnedFields proves a caller cannot
// attribute an invite to somebody else or forge its recorded client.
func TestCreateMassInviteOverwritesServerOwnedFields(t *testing.T) {
	const (
		spaceID  = coretypes.SpaceID("space1")
		callerID = "real-caller"
	)
	invite := validMassInvite(spaceID)
	invite.FromUserID = "spoofed-victim"
	invite.From.UserID = "spoofed-victim"
	invite.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "forged", RemoteAddr: "10.0.0.1"}

	access := &massInviteAccess{
		db:          sneatcoretesting.NewMemoryDB(),
		spaceID:     spaceID,
		callerUID:   callerID,
		callerRoles: []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleMember},
	}
	service := newMassInviteService(access)
	ctx := facade.NewContextWithUserID(context.Background(), callerID)

	response, err := service.CreateMassInvite(ctx, CreateMassInviteRequest{Invite: invite}, remoteClientInfo)
	require.NoError(t, err)
	require.NotNil(t, response.Invite.Data)
	assert.Equal(t, callerID, response.Invite.Data.FromUserID, "fromUserID must be taken from the context, not the body")
	assert.Equal(t, callerID, response.Invite.Data.From.UserID, "from.userID must be taken from the context, not the body")
	assert.Equal(t, "unit-test", response.Invite.Data.Created.Client.HostOrApp, "client info must be server-derived")
	assert.Equal(t, "127.0.0.1", response.Invite.Data.Created.Client.RemoteAddr)
}

// TestCreateMassInviteEnforcesSpaceMembership proves the endpoint now runs
// inside a space transaction. Previously it used a bare DB transaction and
// would happily write into ANY space.
func TestCreateMassInviteEnforcesSpaceMembership(t *testing.T) {
	const spaceID = coretypes.SpaceID("space1")

	t.Run("a different space is refused", func(t *testing.T) {
		access := &massInviteAccess{
			db:          sneatcoretesting.NewMemoryDB(),
			spaceID:     spaceID,
			callerUID:   "caller",
			callerRoles: []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleMember},
		}
		service := newMassInviteService(access)
		ctx := facade.NewContextWithUserID(context.Background(), "caller")
		_, err := service.CreateMassInvite(ctx,
			CreateMassInviteRequest{Invite: validMassInvite("someone-elses-space")}, remoteClientInfo)
		require.Error(t, err)
	})

	t.Run("a caller with no contact in the space is refused", func(t *testing.T) {
		access := &massInviteAccess{
			db:        sneatcoretesting.NewMemoryDB(),
			spaceID:   spaceID,
			callerUID: "", // no contact brief is created for the caller
		}
		service := newMassInviteService(access)
		ctx := facade.NewContextWithUserID(context.Background(), "outsider")
		_, err := service.CreateMassInvite(ctx,
			CreateMassInviteRequest{Invite: validMassInvite(spaceID)}, remoteClientInfo)
		require.Error(t, err)
		require.ErrorIs(t, err, facade.ErrForbidden)
	})
}

// TestCreateMassInviteAppliesRoleCap proves the mass-invite endpoint is not a
// cheaper route to an elevated grant than create_invite_for_member.
func TestCreateMassInviteAppliesRoleCap(t *testing.T) {
	const spaceID = coretypes.SpaceID("space1")

	newService := func(roles ...const4contactus.SpaceMemberRole) *Service {
		return newMassInviteService(&massInviteAccess{
			db:          sneatcoretesting.NewMemoryDB(),
			spaceID:     spaceID,
			callerUID:   "caller",
			callerRoles: roles,
		})
	}
	ctx := facade.NewContextWithUserID(context.Background(), "caller")
	withRole := func(role const4contactus.SpaceMemberRole) CreateMassInviteRequest {
		invite := validMassInvite(spaceID)
		invite.MemberRole = role
		return CreateMassInviteRequest{Invite: invite}
	}

	t.Run("member requesting owner is refused", func(t *testing.T) {
		service := newService(const4contactus.SpaceMemberRoleMember)
		_, err := service.CreateMassInvite(ctx, withRole(const4contactus.SpaceMemberRoleOwner), remoteClientInfo)
		require.Error(t, err)
		require.ErrorIs(t, err, facade.ErrForbidden)
	})

	t.Run("member requesting customer is allowed", func(t *testing.T) {
		service := newService(const4contactus.SpaceMemberRoleMember)
		_, err := service.CreateMassInvite(ctx, withRole(const4contactus.SpaceMemberRoleCustomer), remoteClientInfo)
		require.NoError(t, err)
	})

	t.Run("owner requesting admin is allowed", func(t *testing.T) {
		service := newService(const4contactus.SpaceMemberRoleMember, const4contactus.SpaceMemberRoleOwner)
		_, err := service.CreateMassInvite(ctx, withRole(const4contactus.SpaceMemberRoleAdmin), remoteClientInfo)
		require.NoError(t, err)
	})

	t.Run("unspecified role is unaffected", func(t *testing.T) {
		service := newService(const4contactus.SpaceMemberRoleMember)
		_, err := service.CreateMassInvite(ctx, withRole(""), remoteClientInfo)
		require.NoError(t, err)
	})
}

// spacelessInvite builds the shape several real products mint today: a mass
// invite with no SpaceID and no MemberRole at all (a poker/preferans table or
// game link, a commitius referee grant -- ADR 0009: commitments are spaceless
// -- or a togethered profile-share invite). None of these carry a space
// concept and none grant a space role, so there is nothing for the
// space-membership gate to protect.
func spacelessInvite() dbo4invitus.InviteDbo {
	var invite dbo4invitus.InviteDbo
	invite.Type = dbo4invitus.InviteTypeMass
	invite.Channel = "link"
	invite.Status = dbo4invitus.InviteStatusPending
	invite.Pin = "1234"
	invite.TargetType = "commitment"
	invite.TargetIDs = []string{"commitment-1", "assignment-1", "referee"}
	invite.CreatedAt = time.Now()
	invite.From = dbo4invitus.InviteFrom{
		InviteContact: dbo4invitus.InviteContact{UserID: "inviter-uid"},
	}
	invite.FromUserID = "inviter-uid"
	return invite
}

// TestCreateMassInviteAllowsSpacelessInviteWithNoMemberRole proves the
// regression this pin-bump surfaced is fixed: a spaceless mass invite that
// grants no MemberRole must still succeed, and must succeed WITHOUT ever
// reaching contactusAccess.RunSpaceContactsTx -- there is no space to check
// membership against, and requiring one would refuse invite flows several
// products depend on (poker/preferans table links, commitius referee grants,
// togethered profile shares) even though none of them present finding 1's
// risk (none carry a MemberRole to escalate).
func TestCreateMassInviteAllowsSpacelessInviteWithNoMemberRole(t *testing.T) {
	access := &massInviteAccess{
		db: sneatcoretesting.NewMemoryDB(),
		// Deliberately configured so that IF the space-membership path were
		// mistakenly taken, it would be refused rather than silently pass:
		// spaceID is empty (never matches a real space) and there is no
		// caller contact brief.
	}
	service := newMassInviteService(access)
	ctx := facade.NewContextWithUserID(context.Background(), "inviter-uid")

	response, err := service.CreateMassInvite(ctx, CreateMassInviteRequest{Invite: spacelessInvite()}, remoteClientInfo)
	require.NoError(t, err)
	require.NotNil(t, response.Invite.Data)
	assert.False(t, access.ran, "a spaceless invite must never reach the space-contacts transaction")
	assert.Empty(t, response.Invite.Data.SpaceID)
}

// TestCreateMassInviteWithNoContactusAccessStillAllowsSpacelessInvite proves
// the spaceless path has no dependency on contactusAccess at all -- unlike
// before this fix, where every CreateMassInvite call, spaceless or not,
// returned "contactus access is not registered" the moment a host (or a
// product's own test suite) had not wired one.
func TestCreateMassInviteWithNoContactusAccessStillAllowsSpacelessInvite(t *testing.T) {
	service := NewService(sneatcoretesting.NewMemoryDB()) // no WithContactusAccess option
	ctx := facade.NewContextWithUserID(context.Background(), "inviter-uid")

	response, err := service.CreateMassInvite(ctx, CreateMassInviteRequest{Invite: spacelessInvite()}, remoteClientInfo)
	require.NoError(t, err)
	require.NotNil(t, response.Invite.Data)
}

// TestCreateMassInviteRefusesSpacelessInviteWithMemberRole is the regression
// guard for finding 1: the SpaceID requirement this fix narrows must still
// fire whenever an invite actually grants a MemberRole, spaceless or not.
// Without this, a spaceless invite would become a way to grant an elevated
// role with no space, no membership check and no role cap at all -- strictly
// worse than the hole finding 1 closed.
func TestCreateMassInviteRefusesSpacelessInviteWithMemberRole(t *testing.T) {
	invite := spacelessInvite()
	invite.MemberRole = const4contactus.SpaceMemberRoleOwner

	access := &massInviteAccess{db: sneatcoretesting.NewMemoryDB()}
	service := newMassInviteService(access)
	ctx := facade.NewContextWithUserID(context.Background(), "inviter-uid")

	_, err := service.CreateMassInvite(ctx, CreateMassInviteRequest{Invite: invite}, remoteClientInfo)
	require.Error(t, err, "a MemberRole-granting invite must still require a space")
	assert.Contains(t, err.Error(), "invite.spaceID")
	assert.False(t, access.ran, "the request must be refused before it reaches any transaction")
}

func TestCreateMassInviteRefusesReservedRole(t *testing.T) {
	const gate = "cm.mass_gate_unique"
	const spaceID = coretypes.SpaceID("cm_mass_space")
	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
		Gate:              gate,
		ReservedSpaceIDs:  []coretypes.SpaceID{spaceID},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    "cm",
		ReservedRoles:     []string{"cm-system", "mentor"},
	}))

	access := &massInviteAccess{
		db:              sneatcoretesting.NewMemoryDB(),
		spaceID:         spaceID,
		callerUID:       "inviter-uid",
		callerRoles:     []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleOwner},
		spaceInviteGate: gate,
	}
	service := newMassInviteService(access)
	ctx := facade.NewContextWithUserID(context.Background(), "inviter-uid")

	invite := spacelessInvite()
	invite.SpaceID = spaceID
	invite.Roles = []string{"contributor"}
	invite.MemberRole = "cm-system"

	_, err := service.CreateMassInvite(ctx, CreateMassInviteRequest{Invite: invite}, remoteClientInfo)
	require.Error(t, err)
	assert.ErrorIs(t, err, facade.ErrForbidden)
}
