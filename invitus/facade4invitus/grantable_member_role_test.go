package facade4invitus

import (
	"context"
	"testing"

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
	"github.com/strongo/strongoapp/with"
)

// briefWithUserAndRoles builds a contact brief that is linked to a user, so a
// session double can resolve it via GetContactBriefByUserID.
func briefWithUserAndRoles(userID string, roles ...const4contactus.SpaceMemberRole) *briefs4contactus.ContactBrief {
	brief := briefWithRoles(roles...)
	brief.UserID = userID
	return brief
}

func briefWithRoles(roles ...const4contactus.SpaceMemberRole) *briefs4contactus.ContactBrief {
	return &briefs4contactus.ContactBrief{
		RolesField: with.RolesField{Roles: roles},
	}
}

// TestValidateGrantableMemberRole closes the privilege-escalation hole found
// while fixing the customer-invite defect (PR #186).
//
// InviteContactRequest.MemberRole is decoded VERBATIM from the authenticated
// caller's JSON body on two live routes -- POST
// /v0/invites/create_invite_for_member and GET
// /v0/invites/invite_link_for_member -- and dbo4invitus.InviteDbo.Validate
// only rejects a present-but-blank value. The sole authorisation on the
// creation path is "the caller is SOME contact in the space, any role"
// (create_invite_to_contact.go:155-160). On claim, that role is granted to the
// invitee's contact-in-space record.
//
// So an ordinary member could mint an invite granting OWNER or ADMIN and claim
// it from a second account. The cap below binds the grantable role to the
// CALLER'S OWN role.
func TestValidateGrantableMemberRole(t *testing.T) {
	owner := briefWithRoles(const4contactus.SpaceMemberRoleMember, const4contactus.SpaceMemberRoleOwner)
	admin := briefWithRoles(const4contactus.SpaceMemberRoleMember, const4contactus.SpaceMemberRoleAdmin)
	creator := briefWithRoles(
		const4contactus.SpaceMemberRoleMember,
		const4contactus.SpaceMemberRoleCreator,
		const4contactus.SpaceMemberRoleOwner,
	)
	member := briefWithRoles(const4contactus.SpaceMemberRoleMember)
	contributor := briefWithRoles(const4contactus.SpaceMemberRoleContributor)

	t.Run("compatibility: an unspecified role stays grantable by anyone", func(t *testing.T) {
		// This is today's universal path -- NO production caller sets
		// MemberRole -- so it must not change for anybody.
		require.NoError(t, validateGrantableMemberRole(member, ""))
		require.NoError(t, validateGrantableMemberRole(contributor, ""))
		require.NoError(t, validateGrantableMemberRole(owner, ""))
	})

	t.Run("refused: a member must not grant elevated roles", func(t *testing.T) {
		for _, role := range []const4contactus.SpaceMemberRole{
			const4contactus.SpaceMemberRoleOwner,
			const4contactus.SpaceMemberRoleAdmin,
			const4contactus.SpaceMemberRoleCreator,
		} {
			err := validateGrantableMemberRole(member, role)
			require.Error(t, err, "an ordinary member must not be able to grant %q", role)
			assert.ErrorIs(t, err, facade.ErrForbidden,
				"refusal must wrap ErrForbidden: sneat-go-core maps it to 403, while ErrUnauthorized maps to 401 and signs SPAs out")
			assert.Contains(t, err.Error(), role, "the error should name the refused role")
		}
	})

	t.Run("allowed: an owner may grant elevated roles", func(t *testing.T) {
		require.NoError(t, validateGrantableMemberRole(owner, const4contactus.SpaceMemberRoleAdmin))
		require.NoError(t, validateGrantableMemberRole(owner, const4contactus.SpaceMemberRoleOwner))
		require.NoError(t, validateGrantableMemberRole(admin, const4contactus.SpaceMemberRoleAdmin))
		require.NoError(t, validateGrantableMemberRole(creator, const4contactus.SpaceMemberRoleOwner))
	})

	t.Run("allowed: a member may grant member and customer", func(t *testing.T) {
		require.NoError(t, validateGrantableMemberRole(member, const4contactus.SpaceMemberRoleMember))
		require.NoError(t, validateGrantableMemberRole(member, const4contactus.SpaceMemberRoleCustomer))
		// ...and so may an elevated caller.
		require.NoError(t, validateGrantableMemberRole(owner, const4contactus.SpaceMemberRoleCustomer))
	})

	t.Run("fails closed: everything else is refused for everyone", func(t *testing.T) {
		// Neither ordinary-grantable nor elevated: refused even for an owner,
		// until the founder ratifies where each belongs. Safe today because no
		// production caller sets MemberRole at all.
		for _, role := range []const4contactus.SpaceMemberRole{
			const4contactus.SpaceMemberRoleContributor,
			const4contactus.SpaceMemberRoleSpectator,
			const4contactus.SpaceMemberRoleExcluded,
			const4contactus.SpaceMemberRoleExMember,
			const4contactus.SpaceMemberRoleAdult,
			const4contactus.SpaceMemberRoleChild,
			"totally-made-up-role",
		} {
			require.Error(t, validateGrantableMemberRole(owner, role),
				"unratified role %q must fail closed even for an owner", role)
			require.Error(t, validateGrantableMemberRole(member, role),
				"unratified role %q must fail closed for a member", role)
		}
	})

	t.Run("a nil caller brief is refused", func(t *testing.T) {
		require.Error(t, validateGrantableMemberRole(nil, const4contactus.SpaceMemberRoleCustomer))
		// ...but the unspecified-role compatibility path is decided before the
		// caller is even consulted, so it stays permitted.
		require.NoError(t, validateGrantableMemberRole(nil, ""))
	})
}

// fakeCallerRoleSession is a ContactSession double that reports a caller
// contact brief with configurable roles, so the wiring test below can drive
// the real CreateOrReuseInviteToContact request path.
type fakeCallerRoleSession struct {
	fakeContactSession
	callerRoles []const4contactus.SpaceMemberRole
}

// newFakeCallerRoleSession seeds the caller's brief into the contacts MAP the
// production lookup actually reads, rather than stubbing the lookup itself.
func newFakeCallerRoleSession(
	space dbo4spaceus.SpaceEntry, callerUserID string, callerRoles ...const4contactus.SpaceMemberRole,
) *fakeCallerRoleSession {
	return &fakeCallerRoleSession{
		fakeContactSession: fakeContactSession{
			space: space,
			contacts: map[string]*briefs4contactus.ContactBrief{
				"caller-contact": briefWithUserAndRoles(callerUserID, callerRoles...),
			},
		},
		callerRoles: callerRoles,
	}
}

// fakeCallerRoleAccess runs RunContactTx against a fakeCallerRoleSession on a
// group space (invites are allowed there, unlike a personal space).
type fakeCallerRoleAccess struct {
	fakeContactusAccessWithSpaceType
	callerRoles []const4contactus.SpaceMemberRole
}

func (f *fakeCallerRoleAccess) RunContactTx(
	ctx facade.ContextWithUser,
	request ContactRequest,
	worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session ContactSession) error,
) error {
	space := dbo4spaceus.NewSpaceEntryWithDbo(request.SpaceID, &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:   coretypes.SpaceTypeGroup,
			Status: dbmodels.StatusActive,
		},
	})
	return worker(ctx, nil, newFakeCallerRoleSession(space, ctx.User().GetUserID(), f.callerRoles...))
}

// TestCreateOrReuseInviteToContactCapsGrantedRole proves the cap is actually
// REACHED from the live request path -- not merely available as a helper.
//
// This is the escalation as an attacker would drive it: an ordinary member
// POSTs a body carrying memberRole="owner" to create_invite_for_member.
func TestCreateOrReuseInviteToContactCapsGrantedRole(t *testing.T) {
	newRequest := func(memberRole const4contactus.SpaceMemberRole) InviteContactRequest {
		return InviteContactRequest{
			ContactRequest: ContactRequest{
				SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "space1"},
				ContactID:    "invitee_1",
			},
			To: dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{
				Channel:   "link",
				ContactID: "invitee_1",
			}},
			MemberRole: memberRole,
		}
	}
	remoteClient := func() dbmodels.RemoteClientInfo {
		return dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}
	}
	newService := func(callerRoles ...const4contactus.SpaceMemberRole) *Service {
		return NewService(
			sneatcoretesting.NewMemoryDB(),
			WithContactusAccess(&fakeCallerRoleAccess{callerRoles: callerRoles}),
		)
	}
	ctx := facade.NewContextWithUserID(context.Background(), "inviter-1")

	t.Run("member attempting an owner-grant is refused", func(t *testing.T) {
		service := newService(const4contactus.SpaceMemberRoleMember)
		_, err := service.CreateOrReuseInviteToContact(ctx, newRequest(const4contactus.SpaceMemberRoleOwner), remoteClient)
		require.Error(t, err)
		require.ErrorIs(t, err, facade.ErrForbidden)
		require.Contains(t, err.Error(), const4contactus.SpaceMemberRoleOwner)
	})

	t.Run("member granting customer gets past the cap", func(t *testing.T) {
		service := newService(const4contactus.SpaceMemberRoleMember)

		// The cap is NOT what stops this one. Execution continues into the real
		// creation path and only stops at the first method this lightweight
		// session double leaves unimplemented -- which is itself the proof that
		// the request passed the cap rather than being refused by it.
		require.PanicsWithValue(t, "not implemented", func() {
			_, _ = service.CreateOrReuseInviteToContact(
				ctx, newRequest(const4contactus.SpaceMemberRoleCustomer), remoteClient)
		}, "a member granting customer must reach past the role cap, not be refused by it")
	})

	t.Run("owner granting admin gets past the cap", func(t *testing.T) {
		service := newService(const4contactus.SpaceMemberRoleMember, const4contactus.SpaceMemberRoleOwner)
		require.PanicsWithValue(t, "not implemented", func() {
			_, _ = service.CreateOrReuseInviteToContact(
				ctx, newRequest(const4contactus.SpaceMemberRoleAdmin), remoteClient)
		}, "an owner granting admin must reach past the role cap, not be refused by it")
	})

	t.Run("unspecified role is unaffected for an ordinary member", func(t *testing.T) {
		service := newService(const4contactus.SpaceMemberRoleMember)
		require.PanicsWithValue(t, "not implemented", func() {
			_, _ = service.CreateOrReuseInviteToContact(ctx, newRequest(""), remoteClient)
		}, "today's universal path (no memberRole) must be untouched by the cap")
	})
}

// TestIsReusableForRequestedRole closes review finding 3.
//
// Capping the REQUESTED role is not enough on its own. The reuse branch of
// createOrReuseInviteToContact looks an existing invite up by
// (to-contact, channel, inviter userID) and, if reusable, returns it WHOLESALE:
// request.MemberRole is discarded and the STORED grant is what the invitee will
// receive on claim. So the value the cap validated is thrown away, and the
// value actually handed out was never checked against this request at all.
func TestIsReusableForRequestedRole(t *testing.T) {
	owner := briefWithRoles(const4contactus.SpaceMemberRoleMember, const4contactus.SpaceMemberRoleOwner)
	member := briefWithRoles(const4contactus.SpaceMemberRoleMember)

	t.Run("refused: a demoted owner must not be handed back their stored owner invite", func(t *testing.T) {
		// The time-of-check gap. This inviter minted memberRole="owner" while
		// they WERE an owner; they have since been demoted to a plain member.
		// Asking for an ordinary invite (memberRole unset -- today's universal
		// request shape, which sails past the creation-side cap because an
		// empty role is always grantable) must not hand back the stored
		// owner-granting invite together with its pin.
		assert.False(t, isReusableForRequestedRole(member, const4contactus.SpaceMemberRoleOwner, ""),
			"a stored owner grant must never be reused for a request that did not ask for it")
		assert.False(t, isReusableForRequestedRole(member, const4contactus.SpaceMemberRoleOwner, const4contactus.SpaceMemberRoleCustomer))
		assert.False(t, isReusableForRequestedRole(member, const4contactus.SpaceMemberRoleAdmin, ""))
	})

	t.Run("refused: a customer request must not be satisfied by a member invite", func(t *testing.T) {
		// The PR #186 regression, with no demotion involved at all. Once
		// frontends start sending memberRole="customer" (which is what the pin
		// bump enables), a pre-existing reusable link invite for the same
		// contact would silently win and grant "member" + space.userIDs --
		// exactly the founder ruling's "customer, never member".
		assert.False(t, isReusableForRequestedRole(member, const4contactus.SpaceMemberRoleMember, const4contactus.SpaceMemberRoleCustomer),
			"a stored member grant must not satisfy a customer request")
		assert.False(t, isReusableForRequestedRole(member, "", const4contactus.SpaceMemberRoleCustomer),
			"an unspecified stored grant resolves to member on claim, so it must not satisfy a customer request either")
		// ...and symmetrically, a stored customer invite must not satisfy a
		// request that asked for ordinary membership.
		assert.False(t, isReusableForRequestedRole(member, const4contactus.SpaceMemberRoleCustomer, const4contactus.SpaceMemberRoleMember))
	})

	t.Run("allowed: the stored grant matches the request and still passes the cap", func(t *testing.T) {
		assert.True(t, isReusableForRequestedRole(member, "", ""),
			"today's universal path -- no memberRole stored, none requested -- must keep reusing invites")
		assert.True(t, isReusableForRequestedRole(member, const4contactus.SpaceMemberRoleCustomer, const4contactus.SpaceMemberRoleCustomer))
		assert.True(t, isReusableForRequestedRole(owner, const4contactus.SpaceMemberRoleOwner, const4contactus.SpaceMemberRoleOwner))
	})

	t.Run("defence in depth: an equal-but-no-longer-grantable stored role is refused", func(t *testing.T) {
		// Unreachable through createOrReuseInviteToContact today, because the
		// requested role is capped BEFORE reuse and an equal stored role would
		// therefore have been refused there first. Asserted anyway so that the
		// day the creation-side cap moves, weakens or is reordered, reuse does
		// not silently become the escalation path.
		assert.False(t, isReusableForRequestedRole(member, const4contactus.SpaceMemberRoleOwner, const4contactus.SpaceMemberRoleOwner),
			"an ordinary member must not be handed back an owner-granting invite even when they ask for one")
		assert.False(t, isReusableForRequestedRole(nil, const4contactus.SpaceMemberRoleCustomer, const4contactus.SpaceMemberRoleCustomer),
			"a caller with no contact brief in the space must not reuse anything role-bearing")
	})
}

// TestValidateClaimedMemberRoleStillGrantable closes review finding 4a.
//
// The creation-side cap cannot reach invites that already exist:
// InviteContactRequest.MemberRole has been accepted verbatim since tag v0.63.0
// and the deployed pin carries it, so the uncapped window is open in
// production right now. ClaimPersonalInvite used the stored grant as-is
// (grantedRole := response.Invite.Data.MemberRole), which made every
// already-minted memberRole:"owner" invite a valid, claimable capability
// forever. Demoting the inviter is the same problem from the other direction.
func TestValidateClaimedMemberRoleStillGrantable(t *testing.T) {
	const (
		inviterUID = "inviter-uid"
		otherUID   = "someone-else-uid"
	)
	newSession := func(inviterRoles ...const4contactus.SpaceMemberRole) *fakeSpaceContactsSession {
		session := &fakeSpaceContactsSession{
			space: dbo4spaceus.NewSpaceEntryWithDbo("space1", &dbo4spaceus.SpaceDbo{
				SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeGroup, Title: "A venue"},
			}),
		}
		if len(inviterRoles) > 0 {
			session.seedContact("inviter-contact", briefWithUserAndRoles(inviterUID, inviterRoles...))
		}
		return session
	}

	t.Run("refused: a stored elevated grant from an inviter who is no longer elevated", func(t *testing.T) {
		for _, grantedRole := range ElevatedSpaceMemberRoles {
			session := newSession(const4contactus.SpaceMemberRoleMember)
			err := validateClaimedMemberRoleStillGrantable(session, inviterUID, grantedRole)
			require.Error(t, err, "a demoted inviter's stored %q grant must not be claimable", grantedRole)
			assert.ErrorIs(t, err, facade.ErrForbidden,
				"refusal must wrap ErrForbidden so the route answers 403, not 401 (which signs SPAs out) or 500")
			assert.Contains(t, err.Error(), grantedRole, "the error should name the refused role")
		}
	})

	t.Run("refused: the inviter is no longer a contact of the space at all", func(t *testing.T) {
		session := newSession() // no contacts: the inviter was removed
		err := validateClaimedMemberRoleStillGrantable(session, inviterUID, const4contactus.SpaceMemberRoleOwner)
		require.Error(t, err)
		assert.ErrorIs(t, err, facade.ErrForbidden)
	})

	t.Run("refused: an elevated grant that records no inviter", func(t *testing.T) {
		// Nothing to re-derive the authority from, so it fails closed. This is
		// also the shape the unhardened create_mass_invite could mint.
		session := newSession(const4contactus.SpaceMemberRoleOwner)
		err := validateClaimedMemberRoleStillGrantable(session, "", const4contactus.SpaceMemberRoleOwner)
		require.Error(t, err)
		assert.ErrorIs(t, err, facade.ErrForbidden)
	})

	t.Run("allowed: the inviter still holds an elevated role", func(t *testing.T) {
		for _, inviterRole := range ElevatedRoleGrantors {
			session := newSession(const4contactus.SpaceMemberRoleMember, inviterRole)
			require.NoError(t,
				validateClaimedMemberRoleStillGrantable(session, inviterUID, const4contactus.SpaceMemberRoleAdmin),
				"an inviter holding %q may still hand out an elevated grant", inviterRole)
		}
	})

	t.Run("refused: an authority-conferring grant, which includes contributor", func(t *testing.T) {
		// contributor is NOT in ElevatedSpaceMemberRoles, but it IS in
		// AuthorityConferringSpaceMemberRoles: it makes canManageMembership
		// true and EnsureSpaceMember honours request.Owner, so conferring it
		// confers the ability to mint owners. This check must read the same
		// table as the direct-write gate or D4's drift reappears here.
		session := newSession(const4contactus.SpaceMemberRoleMember)
		err := validateClaimedMemberRoleStillGrantable(
			session, inviterUID, const4contactus.SpaceMemberRoleContributor)
		require.Error(t, err, "a non-elevated inviter must not confer contributor")
		assert.ErrorIs(t, err, facade.ErrForbidden)
	})

	t.Run("unaffected: grants that confer nothing are decided before the inviter is consulted", func(t *testing.T) {
		// Deliberately NOT failed closed: these cannot escalate, and refusing
		// them here would break pending invites for no security gain. Note the
		// session has no contacts at all and the inviter uid is unknown to it.
		session := newSession()
		for _, grantedRole := range []const4contactus.SpaceMemberRole{
			const4contactus.SpaceMemberRoleMember,
			const4contactus.SpaceMemberRoleCustomer,
			const4contactus.SpaceMemberRoleSpectator,
			"some-product-specific-role",
			"",
		} {
			require.NoError(t, validateClaimedMemberRoleStillGrantable(session, otherUID, grantedRole),
				"a non-elevated stored grant (%q) must keep claiming exactly as before", grantedRole)
		}
	})
}

// TestValidateSpaceMemberRoleWrite closes review finding 2's policy half: the
// shared table that contactus's update_contact calls, so the invite cap and
// the direct contact-role edit cannot drift apart.
//
// The cap reads the caller's roles from the contactus space-module brief
// (contacts.<id>.roles). That exact field is writable by the caller through
// POST /v0/contactus/update_contact, whose only authorisation is space
// membership -- no allow-list, no authority check, no "is this my own
// contact?" test. So before this gate the invite cap was one HTTP call deep:
// add "owner" to your own contact, then mint an owner-granting invite.
func TestValidateSpaceMemberRoleWrite(t *testing.T) {
	var (
		member = []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleMember}
		owner  = []const4contactus.SpaceMemberRole{
			const4contactus.SpaceMemberRoleMember, const4contactus.SpaceMemberRoleOwner}
		contributor = []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleContributor}
	)
	const (
		self  = true
		other = false
	)
	add := func(roles ...const4contactus.SpaceMemberRole) []const4contactus.SpaceMemberRole { return roles }

	t.Run("refused: self-elevation, for everyone including an owner", func(t *testing.T) {
		// The escalation the review reproduced:
		// {"contactID":"<own>","roles":{"add":["owner"]}}.
		for _, role := range ElevatedSpaceMemberRoles {
			err := ValidateSpaceMemberRoleWrite(member, self, add(role), nil)
			require.Error(t, err, "a member must not add %q to their own contact", role)
			assert.ErrorIs(t, err, facade.ErrForbidden)
			assert.ErrorIs(t, err, ErrCannotElevateOwnContact)

			// ...and an owner is refused too. They gain nothing from the write,
			// and the rule stays one line of reasoning instead of two.
			assert.ErrorIs(t, ValidateSpaceMemberRoleWrite(owner, self, add(role), nil),
				ErrCannotElevateOwnContact,
				"self-elevation is refused regardless of the caller's own authority")
		}
	})

	t.Run("refused: a non-elevated caller writing an elevated role onto someone else", func(t *testing.T) {
		for _, callerRoles := range [][]const4contactus.SpaceMemberRole{member, contributor, nil} {
			err := ValidateSpaceMemberRoleWrite(callerRoles, other, add(const4contactus.SpaceMemberRoleAdmin), nil)
			require.Error(t, err)
			assert.ErrorIs(t, err, facade.ErrForbidden)
			assert.NotErrorIs(t, err, ErrCannotElevateOwnContact,
				"promoting someone else is a missing-authority refusal, not a self-elevation one")
		}
	})

	t.Run("refused: a non-elevated caller REMOVING an elevated role", func(t *testing.T) {
		// The same hole from the other side: an ordinary member stripping
		// "owner" off the founder is a hostile takeover, not an edit.
		err := ValidateSpaceMemberRoleWrite(member, other, nil, add(const4contactus.SpaceMemberRoleOwner))
		require.Error(t, err)
		assert.ErrorIs(t, err, facade.ErrForbidden)
	})

	t.Run("allowed: an owner promotes someone else", func(t *testing.T) {
		require.NoError(t, ValidateSpaceMemberRoleWrite(owner, other, add(const4contactus.SpaceMemberRoleAdmin), nil))
		require.NoError(t, ValidateSpaceMemberRoleWrite(owner, other, add(const4contactus.SpaceMemberRoleOwner), nil))
		require.NoError(t, ValidateSpaceMemberRoleWrite(owner, other, nil, add(const4contactus.SpaceMemberRoleOwner)),
			"an owner may demote another owner")
	})

	t.Run("allowed: an owner steps down from their own contact", func(t *testing.T) {
		require.NoError(t, ValidateSpaceMemberRoleWrite(owner, self, nil, add(const4contactus.SpaceMemberRoleOwner)),
			"self-REMOVAL is not elevation and stays allowed for an already-elevated caller")
	})

	t.Run("unaffected: the ordinary vocabulary stays writable by any member", func(t *testing.T) {
		// This is the compatibility contract. Failing closed here -- as the
		// INVITE cap deliberately does -- would break live features, including
		// the schoolus stream's group membership, which rides the same roles
		// array under a reserved "group:" prefix.
		for _, role := range []const4contactus.SpaceMemberRole{
			const4contactus.SpaceMemberRoleMember,
			const4contactus.SpaceMemberRoleCustomer,
			// NB contributor is deliberately NOT here any more -- see
			// TestContributorIsAuthorityConferringForDirectWrites below.
			const4contactus.SpaceMemberRoleSpectator,
			const4contactus.SpaceMemberRoleAdult,
			const4contactus.SpaceMemberRoleChild,
			const4contactus.SpaceMemberRoleExMember,
			"group:7a",
			"some-product-specific-role",
		} {
			require.NoError(t, ValidateSpaceMemberRoleWrite(member, other, add(role), nil),
				"a member must still be able to write %q to another contact", role)
			require.NoError(t, ValidateSpaceMemberRoleWrite(member, self, add(role), nil),
				"a member must still be able to write %q to their OWN contact", role)
			require.NoError(t, ValidateSpaceMemberRoleWrite(member, other, nil, add(role)),
				"a member must still be able to remove %q", role)
		}
		require.NoError(t, ValidateSpaceMemberRoleWrite(nil, self, nil, nil),
			"an empty request is decided before the caller is consulted")
	})

	t.Run("a mixed request is judged by its elevated part", func(t *testing.T) {
		// Smuggling an elevated role in alongside ordinary ones must not slip
		// past: the whole write is refused, not partially applied.
		err := ValidateSpaceMemberRoleWrite(member, self,
			add(const4contactus.SpaceMemberRoleMember, "group:7a", const4contactus.SpaceMemberRoleOwner), nil)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrCannotElevateOwnContact)
	})
}

// TestContributorIsAuthorityConferringForDirectWrites pins a DELIBERATE
// behaviour change: `contributor` used to be part of the ordinary, freely
// writable vocabulary on this surface, and an earlier version of the test above
// asserted exactly that.
//
// It was a policy-table drift, and an escalation path. contactus's
// canManageMembership counts a contributor as someone who may manage
// membership, and EnsureSpaceMember can mint owners -- so a member who could
// add `contributor` to their OWN contact could self-appoint into membership
// management, through a write the gate deliberately permitted. The round's own
// doc comment calls that exact situation ("elevated for invites but ordinary
// for direct contact edits") an escalation path.
//
// Resolution: ONE table. AuthorityConferringSpaceMemberRoles covers the direct
// write surface, HasSpaceManagementAuthority is the predicate, and contactus's
// canManageMembership consumes it instead of keeping its own list.
//
// Note the asymmetry is intentional and unchanged: for INVITES contributor is
// still refused outright (it is in neither OrdinaryGrantableRoles nor
// ElevatedSpaceMemberRoles), which is stricter than requiring authority.
func TestContributorIsAuthorityConferringForDirectWrites(t *testing.T) {
	member := []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleMember}
	owner := []const4contactus.SpaceMemberRole{
		const4contactus.SpaceMemberRoleMember, const4contactus.SpaceMemberRoleOwner}
	contributor := []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleContributor}

	t.Run("a member may not self-add contributor", func(t *testing.T) {
		err := ValidateSpaceMemberRoleWrite(member, true,
			[]const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleContributor}, nil)
		require.Error(t, err, "self-appointing into membership management must be refused")
		assert.ErrorIs(t, err, ErrCannotElevateOwnContact)
	})

	t.Run("a member may not grant contributor to anyone", func(t *testing.T) {
		err := ValidateSpaceMemberRoleWrite(member, false,
			[]const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleContributor}, nil)
		require.Error(t, err)
		assert.ErrorIs(t, err, facade.ErrForbidden)
	})

	t.Run("an owner may grant contributor", func(t *testing.T) {
		require.NoError(t, ValidateSpaceMemberRoleWrite(owner, false,
			[]const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleContributor}, nil))
	})

	t.Run("a contributor is not itself a grantor of authority", func(t *testing.T) {
		// Holding contributor confers management, but NOT the right to hand
		// authority to others -- ElevatedRoleGrantors stays owner/admin/creator,
		// so a contributor cannot mint more contributors or any elevated role.
		err := ValidateSpaceMemberRoleWrite(contributor, false,
			[]const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleContributor}, nil)
		require.Error(t, err)
		assert.ErrorIs(t, err, facade.ErrForbidden)
	})

	t.Run("HasSpaceManagementAuthority is the one shared predicate", func(t *testing.T) {
		assert.True(t, HasSpaceManagementAuthority(contributor))
		assert.True(t, HasSpaceManagementAuthority(owner))
		assert.True(t, HasSpaceManagementAuthority(
			[]const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleAdmin}))
		assert.True(t, HasSpaceManagementAuthority(
			[]const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleCreator}))
		assert.False(t, HasSpaceManagementAuthority(member))
		assert.False(t, HasSpaceManagementAuthority(nil))
	})

	t.Run("the INVITE cap is unchanged: contributor stays refused outright", func(t *testing.T) {
		require.Error(t, ValidateGrantableSpaceMemberRole(owner, const4contactus.SpaceMemberRoleContributor),
			"an invite may not grant contributor even for an owner -- stricter than the write surface")
	})

	t.Run("reserved roles refused on invite grant and direct write", func(t *testing.T) {
		const gate = "cm.grantable_system_gate"
		require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
			Gate:                gate,
			ReservedSpaceIDs:    []coretypes.SpaceID{"cm_grantable_space"},
			RequiredSpaceType:   coretypes.SpaceTypeCompany,
			RequiredMarker:      "cm",
			ReservedRoles:       []string{"mentor", "cm-system"},
			RoleOnlyInviteRoles: []string{"mentor"},
		}))

		// 1. Ungated invite cap: neither mentor nor cm-system is recognized
		for _, reservedRole := range []string{"mentor", "cm-system"} {
			err := ValidateGrantableSpaceMemberRole(owner, const4contactus.SpaceMemberRole(reservedRole))
			require.Error(t, err)
			assert.ErrorIs(t, err, facade.ErrForbidden)
		}

		// 2. Gate-aware invite cap:
		// Owner can grant role-only invite role "mentor"
		require.NoError(t, ValidateGrantableSpaceMemberRoleForGate(gate, owner, "mentor"))
		// Ordinary member cannot grant role-only invite role "mentor"
		errMemberMentor := ValidateGrantableSpaceMemberRoleForGate(gate, member, "mentor")
		require.Error(t, errMemberMentor)
		assert.ErrorIs(t, errMemberMentor, facade.ErrForbidden)

		// System role "cm-system" cannot be granted by anyone via invites
		errOwnerSystem := ValidateGrantableSpaceMemberRoleForGate(gate, owner, "cm-system")
		require.Error(t, errOwnerSystem)
		assert.ErrorIs(t, errOwnerSystem, facade.ErrForbidden)
		errMemberSystem := ValidateGrantableSpaceMemberRoleForGate(gate, member, "cm-system")
		require.Error(t, errMemberSystem)
		assert.ErrorIs(t, errMemberSystem, facade.ErrForbidden)

		// Non-matching gate rejects "mentor"
		errOtherGate := ValidateGrantableSpaceMemberRoleForGate("other_gate", owner, "mentor")
		require.Error(t, errOtherGate)
		assert.ErrorIs(t, errOtherGate, facade.ErrForbidden)

		// 3. Direct write cap: cannot directly add or remove reserved roles on generic or gated routes
		for _, reservedRole := range []string{"mentor", "cm-system"} {
			errAdd := ValidateSpaceMemberRoleWriteForGate(gate, owner, false, []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRole(reservedRole)}, nil)
			require.Error(t, errAdd)
			assert.ErrorIs(t, errAdd, facade.ErrForbidden)

			errRemove := ValidateSpaceMemberRoleWriteForGate(gate, owner, false, nil, []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRole(reservedRole)})
			require.Error(t, errRemove)
			assert.ErrorIs(t, errRemove, facade.ErrForbidden)
		}
	})
}
