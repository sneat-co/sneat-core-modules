package facade4invitus

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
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

func (f *fakeCallerRoleSession) GetContactBriefByUserID(string) (string, *briefs4contactus.ContactBrief) {
	return "caller-contact", briefWithRoles(f.callerRoles...)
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
	return worker(ctx, nil, &fakeCallerRoleSession{
		fakeContactSession: fakeContactSession{space: space},
		callerRoles:        f.callerRoles,
	})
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
