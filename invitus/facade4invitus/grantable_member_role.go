package facade4invitus

import (
	"fmt"
	"slices"

	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/facade"
)

// elevatedSpaceMemberRoles are the roles that confer authority OVER the space
// -- who may manage it, and who may hand that authority to others. Granting one
// through an invite is equivalent to promoting someone, so it requires a caller
// who already holds such authority (see elevatedRoleGrantors).
var elevatedSpaceMemberRoles = []const4contactus.SpaceMemberRole{
	const4contactus.SpaceMemberRoleOwner,
	const4contactus.SpaceMemberRoleAdmin,
	const4contactus.SpaceMemberRoleCreator,
}

// elevatedRoleGrantors are the caller roles permitted to grant an elevated
// role. A space's creator is given member+creator+owner+contributor at creation
// (facade4spaceus.createSpace), so this set never locks a space's own founder
// out of administering it.
var elevatedRoleGrantors = []const4contactus.SpaceMemberRole{
	const4contactus.SpaceMemberRoleOwner,
	const4contactus.SpaceMemberRoleAdmin,
	const4contactus.SpaceMemberRoleCreator,
}

// ordinaryGrantableRoles are the roles ANY contact of the space may grant
// through an invite: ordinary membership, and the non-member "customer" of the
// founder ruling of 2026-08-19. Neither confers authority over the space --
// customer explicitly does not even confer read of it (see
// facade4invitus.nonSpaceMemberRoles).
var ordinaryGrantableRoles = []const4contactus.SpaceMemberRole{
	const4contactus.SpaceMemberRoleMember,
	const4contactus.SpaceMemberRoleCustomer,
}

// validateGrantableMemberRole caps the role an invite may grant by the role its
// CREATOR already holds in the same space.
//
// Why this exists: InviteContactRequest.MemberRole is decoded verbatim from the
// authenticated caller's JSON body on two live routes (http_create_invite_for_member.go),
// dbo4invitus.InviteDbo.Validate only rejects a present-but-blank value, and the
// creation path's sole authorisation is "the caller is SOME contact in the
// space, any role". Without this cap an ordinary member could mint an invite
// granting owner or admin and claim it from a second account.
//
// The policy is deliberately CONSERVATIVE and fails CLOSED:
//
//   - an EMPTY role is always permitted. That is today's universal path -- no
//     production caller sets MemberRole -- and the claim resolves it to
//     SpaceMemberRoleMember exactly as it always has. Nothing in flight breaks.
//   - member and customer may be granted by any contact of the space.
//   - owner, admin and creator may be granted only by a caller who already
//     holds one of them.
//   - EVERY other value -- contributor, spectator, excluded, ex-member, adult,
//     child, or an unrecognised string -- is refused for everyone, including an
//     owner, until the founder ratifies which tier it belongs to. Refusing a
//     role nobody grants today costs nothing; guessing it into the wrong tier
//     could hand out authority.
//
// Refusals wrap facade.ErrUnauthorized so the route answers 403 rather than 500.
func validateGrantableMemberRole(
	callerBrief *briefs4contactus.ContactBrief,
	memberRole const4contactus.SpaceMemberRole,
) error {
	if memberRole == "" {
		// Decided before the caller is consulted: the unspecified-role path is
		// unchanged for everyone.
		return nil
	}
	if callerBrief == nil {
		return fmt.Errorf(
			"%w: cannot grant space member role %q: the caller has no contact record in this space",
			facade.ErrUnauthorized, memberRole)
	}
	if slices.Contains(ordinaryGrantableRoles, memberRole) {
		return nil
	}
	if slices.Contains(elevatedSpaceMemberRoles, memberRole) {
		for _, grantor := range elevatedRoleGrantors {
			if callerBrief.HasRole(grantor) {
				return nil
			}
		}
		return fmt.Errorf(
			"%w: cannot grant space member role %q: only a space owner, admin or creator may grant it",
			facade.ErrUnauthorized, memberRole)
	}
	return fmt.Errorf(
		"%w: cannot grant space member role %q: it is not a role an invite may grant",
		facade.ErrUnauthorized, memberRole)
}
