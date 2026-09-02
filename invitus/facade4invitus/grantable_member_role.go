package facade4invitus

import (
	"fmt"
	"slices"

	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/facade"
)

// ElevatedSpaceMemberRoles are the roles that confer authority OVER the space
// -- who may manage it, and who may hand that authority to others. Granting one
// is equivalent to promoting someone, so it requires a caller who already holds
// such authority (see ElevatedRoleGrantors).
//
// Exported so every surface that can WRITE a space member role enforces one
// policy. There must be no second copy of this table: a role that is elevated
// for invites but ordinary for direct contact edits is an escalation path (see
// the contactus update_contact finding).
var ElevatedSpaceMemberRoles = []const4contactus.SpaceMemberRole{
	const4contactus.SpaceMemberRoleOwner,
	const4contactus.SpaceMemberRoleAdmin,
	const4contactus.SpaceMemberRoleCreator,
}

// ElevatedRoleGrantors are the caller roles permitted to grant an elevated
// role. A space's creator is given member+creator+owner+contributor at creation
// (facade4spaceus.createSpace), so this set never locks a space's own founder
// out of administering it.
var ElevatedRoleGrantors = []const4contactus.SpaceMemberRole{
	const4contactus.SpaceMemberRoleOwner,
	const4contactus.SpaceMemberRoleAdmin,
	const4contactus.SpaceMemberRoleCreator,
}

// OrdinaryGrantableRoles are the roles ANY contact of the space may grant:
// ordinary membership, and the non-member "customer" of the founder ruling of
// 2026-08-19. Neither confers authority over the space -- customer explicitly
// does not even confer read of it (see facade4invitus.nonSpaceMemberRoles).
var OrdinaryGrantableRoles = []const4contactus.SpaceMemberRole{
	const4contactus.SpaceMemberRoleMember,
	const4contactus.SpaceMemberRoleCustomer,
}

// IsElevatedSpaceMemberRole reports whether role confers authority over a
// space, and so may only be granted by an already-elevated caller.
func IsElevatedSpaceMemberRole(role const4contactus.SpaceMemberRole) bool {
	return slices.Contains(ElevatedSpaceMemberRoles, role)
}

// HasElevatedSpaceMemberRole reports whether any of callerRoles is a role
// permitted to grant an elevated role.
func HasElevatedSpaceMemberRole(callerRoles []const4contactus.SpaceMemberRole) bool {
	for _, grantor := range ElevatedRoleGrantors {
		if slices.Contains(callerRoles, grantor) {
			return true
		}
	}
	return false
}

// ValidateGrantableSpaceMemberRole caps the space member role a caller may
// grant by the roles that caller already holds in the SAME space. It is the
// single policy for every surface that can write a space member role -- invite
// creation, invite claim, and contactus's direct contact-role edits.
//
// The policy is deliberately CONSERVATIVE and fails CLOSED:
//
//   - an EMPTY role is always permitted. For invites that is today's universal
//     path (no production caller sets MemberRole) and the claim resolves it to
//     SpaceMemberRoleMember exactly as it always has.
//   - member and customer may be granted by any contact of the space.
//   - owner, admin and creator may be granted only by a caller who already
//     holds one of them.
//   - EVERY other value -- contributor, spectator, excluded, ex-member, adult,
//     child, or an unrecognised string -- is refused for everyone, including an
//     owner, until the founder ratifies which tier it belongs to. Refusing a
//     role nobody grants today costs nothing; guessing it into the wrong tier
//     could hand out authority.
//
// Refusals wrap facade.ErrForbidden, which sneat-go-core maps to HTTP 403
// (httpserver.IsForbiddenError, since v0.67.4). ErrUnauthorized would map to
// 401 and sign SPAs out on what is really a policy refusal, not an expired
// token.
func ValidateGrantableSpaceMemberRole(
	callerRoles []const4contactus.SpaceMemberRole,
	role const4contactus.SpaceMemberRole,
) error {
	if role == "" {
		// Decided before the caller is consulted: the unspecified-role path is
		// unchanged for everyone.
		return nil
	}
	if slices.Contains(OrdinaryGrantableRoles, role) {
		return nil
	}
	if IsElevatedSpaceMemberRole(role) {
		if HasElevatedSpaceMemberRole(callerRoles) {
			return nil
		}
		return fmt.Errorf(
			"%w: cannot grant space member role %q: only a space owner, admin or creator may grant it",
			facade.ErrForbidden, role)
	}
	return fmt.Errorf(
		"%w: cannot grant space member role %q: it is not a role that may be granted",
		facade.ErrForbidden, role)
}

// validateGrantableMemberRole caps the role an invite may grant by the role its
// CREATOR already holds in the same space.
//
// Why this exists: InviteContactRequest.MemberRole is decoded verbatim from the
// authenticated caller's JSON body on two live routes
// (http_create_invite_for_member.go), dbo4invitus.InviteDbo.Validate only
// rejects a present-but-blank value, and the creation path's own authorisation
// is merely "the caller is SOME contact in the space, any role". Without this
// cap an ordinary member could mint an invite granting owner or admin and claim
// it from a second account.
func validateGrantableMemberRole(
	callerBrief *briefs4contactus.ContactBrief,
	memberRole const4contactus.SpaceMemberRole,
) error {
	if memberRole == "" {
		return nil
	}
	if callerBrief == nil {
		return fmt.Errorf(
			"%w: cannot grant space member role %q: the caller has no contact record in this space",
			facade.ErrForbidden, memberRole)
	}
	return ValidateGrantableSpaceMemberRole(callerBrief.Roles, memberRole)
}

// isReusableForRequestedRole reports whether an existing invite may be handed
// back for this request instead of minting a fresh one.
//
// Capping the REQUESTED role is not sufficient on its own: the reuse branch
// returns the STORED invite, whose MemberRole was capped against whatever the
// inviter held when it was minted and which the current request never sees. An
// invite is therefore only reusable when its stored grant BOTH still passes the
// cap for the caller as they are NOW -- closing the demote-then-reuse gap -- and
// matches the role this request actually asked for, so a "customer" request can
// never be silently satisfied by a stored "member" invite.
func isReusableForRequestedRole(
	callerBrief *briefs4contactus.ContactBrief,
	storedRole, requestedRole const4contactus.SpaceMemberRole,
) bool {
	if storedRole != requestedRole {
		return false
	}
	return validateGrantableMemberRole(callerBrief, storedRole) == nil
}

// validateClaimedMemberRoleStillGrantable is the CLAIM-side half of the cap.
//
// Invites minted before the creation-side cap existed -- InviteContactRequest
// accepted MemberRole verbatim from tag v0.63.0 onward, and the deployed pin
// carries it -- remain stored, valid and claimable. The creation-side cap
// cannot reach them. An inviter demoted since minting is the same problem from
// the other direction.
//
// So at claim time an ELEVATED stored grant is re-checked against the inviter's
// CURRENT roles in the space. Non-elevated grants are deliberately left alone:
// they cannot escalate, and failing them closed here would break pending
// invites for no security gain (grantsSpaceUserID still applies its own
// fail-safe to unrecognised roles).
func validateClaimedMemberRoleStillGrantable(
	session SpaceContactsSession,
	inviterUserID string,
	grantedRole const4contactus.SpaceMemberRole,
) error {
	if !IsElevatedSpaceMemberRole(grantedRole) {
		return nil
	}
	if inviterUserID == "" {
		return fmt.Errorf(
			"%w: invite grants elevated space member role %q but records no inviter",
			facade.ErrForbidden, grantedRole)
	}
	_, inviterBrief := session.GetContactBriefByUserID(inviterUserID)
	if inviterBrief == nil {
		return fmt.Errorf(
			"%w: invite grants elevated space member role %q but its inviter is no longer a contact of this space",
			facade.ErrForbidden, grantedRole)
	}
	if !HasElevatedSpaceMemberRole(inviterBrief.Roles) {
		return fmt.Errorf(
			"%w: invite grants elevated space member role %q but its inviter is not a space owner, admin or creator",
			facade.ErrForbidden, grantedRole)
	}
	return nil
}
