package facade4invitus

import (
	"fmt"
	"slices"

	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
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

// AuthorityConferringSpaceMemberRoles are the roles whose DIRECT WRITE onto a
// contact requires an already-authorised caller, because holding one confers
// authority over the space itself.
//
// It is ElevatedSpaceMemberRoles plus `contributor`, and the difference is the
// point. `contributor` is not elevated for INVITES -- an invite may not grant
// it at all -- but contactus's canManageMembership counts a contributor as
// someone who may manage membership, and EnsureSpaceMember can mint owners. So
// a member able to add `contributor` to their own contact could self-appoint
// into membership management. That is precisely the "elevated for one surface,
// ordinary for another" drift this file exists to prevent, so the write side
// takes the union.
//
// HasSpaceManagementAuthority is the matching predicate; contactus's
// canManageMembership consumes it, so there is ONE table.
var AuthorityConferringSpaceMemberRoles = []const4contactus.SpaceMemberRole{
	const4contactus.SpaceMemberRoleOwner,
	const4contactus.SpaceMemberRoleAdmin,
	const4contactus.SpaceMemberRoleCreator,
	const4contactus.SpaceMemberRoleContributor,
}

// IsAuthorityConferringSpaceMemberRole reports whether writing role onto a
// contact requires an already-authorised caller.
func IsAuthorityConferringSpaceMemberRole(role const4contactus.SpaceMemberRole) bool {
	return slices.Contains(AuthorityConferringSpaceMemberRoles, role)
}

// HasSpaceManagementAuthority reports whether any of roles lets its holder
// manage a space's membership. It is the single source of truth for that
// question: contactus's canManageMembership delegates here rather than keeping
// its own copy of the list.
func HasSpaceManagementAuthority(roles []const4contactus.SpaceMemberRole) bool {
	for _, role := range AuthorityConferringSpaceMemberRoles {
		if slices.Contains(roles, role) {
			return true
		}
	}
	return false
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
// ValidateGrantableSpaceMemberRoleForGate caps the space member role a caller may
// grant by the roles that caller already holds in the SAME space, evaluated against
// the space's invite gate policy.
func ValidateGrantableSpaceMemberRoleForGate(
	gate string,
	callerRoles []const4contactus.SpaceMemberRole,
	role const4contactus.SpaceMemberRole,
) error {
	if role == "" {
		return nil
	}
	if contract4spaceus.IsReservedRoleForGate(gate, string(role)) {
		if contract4spaceus.IsRoleOnlyInviteRoleForGate(gate, string(role)) {
			if HasElevatedSpaceMemberRole(callerRoles) {
				return nil
			}
			return fmt.Errorf(
				"%w: cannot grant role-only invite role %q: only a space owner, admin or creator may grant it",
				facade.ErrForbidden, role)
		}
		return fmt.Errorf(
			"%w: cannot grant reserved space member role %q",
			facade.ErrForbidden, role)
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

func ValidateGrantableSpaceMemberRole(
	callerRoles []const4contactus.SpaceMemberRole,
	role const4contactus.SpaceMemberRole,
) error {
	return ValidateGrantableSpaceMemberRoleForGate("", callerRoles, role)
}

// ErrCannotElevateOwnContact is the refusal for a caller trying to write an
// elevated role onto their OWN contact. It is separated from the generic
// refusal because it is unconditional: even an owner is refused, so the reason
// is not "you lack authority" and an operator reading a log should not go
// looking for a missing role.
var ErrCannotElevateOwnContact = fmt.Errorf(
	"%w: a caller may not write an elevated space member role onto their own contact", facade.ErrForbidden)

// ValidateSpaceMemberRoleWrite caps a DIRECT write of space member roles onto a
// contact -- contactus's update_contact -- as opposed to a role an INVITE will
// grant later (ValidateGrantableSpaceMemberRole).
//
// Both surfaces write the same field: update_contact persists roles to the
// contact document AND to contacts.<id>.roles in the space module, which is
// exactly what the invite cap reads back as the caller's authority. Without
// this gate the invite cap is one HTTP call deep -- add "owner" to your own
// contact, then mint an owner-granting invite -- so the two must share one
// policy table or they will drift apart into an escalation path.
//
// Two rules, and deliberately only two:
//
//  1. Writing an elevated role (owner/admin/creator, see
//     ElevatedSpaceMemberRoles) requires a caller who already holds one.
//     Removal counts as a write: letting an ordinary member strip "owner" off
//     the founder is the same hole viewed from the other side.
//  2. Nobody may ADD an elevated role to their OWN contact -- not even an
//     owner. A caller who already holds the role gains nothing from the write,
//     and one who does not is escalating; refusing outright removes the whole
//     class of confused-deputy reasoning. Self-REMOVAL stays allowed (an owner
//     may step down), and is reachable only by an already-elevated caller.
//
// Everything else in the vocabulary is untouched and stays writable by any
// contact of the space: member, customer, contributor, spectator, adult,
// child, and product-specific strings such as schoolus's "group:<id>". Unlike
// ValidateGrantableSpaceMemberRole -- which fails CLOSED because no production
// caller sets an invite's memberRole at all, so refusing costs nothing -- this
// surface is in active use across the fleet, and failing closed here would
// break live features rather than costing nothing.
func ValidateSpaceMemberRoleWriteForGate(
	gate string,
	callerRoles []const4contactus.SpaceMemberRole,
	targetIsCaller bool,
	rolesToAdd, rolesToRemove []const4contactus.SpaceMemberRole,
) error {
	for _, r := range append(rolesToAdd, rolesToRemove...) {
		if contract4spaceus.IsReservedRoleForGate(gate, string(r)) {
			return fmt.Errorf(
				"%w: cannot directly modify reserved space member role %q",
				facade.ErrForbidden, r)
		}
	}
	addsElevated := containsAuthorityConferringRole(rolesToAdd)
	if !addsElevated && !containsAuthorityConferringRole(rolesToRemove) {
		// The ordinary vocabulary is decided before the caller is consulted.
		return nil
	}
	if addsElevated && targetIsCaller {
		return ErrCannotElevateOwnContact
	}
	if !HasElevatedSpaceMemberRole(callerRoles) {
		return fmt.Errorf(
			"%w: only a space owner, admin or creator may write an elevated space member role",
			facade.ErrForbidden)
	}
	return nil
}

func ValidateSpaceMemberRoleWrite(
	callerRoles []const4contactus.SpaceMemberRole,
	targetIsCaller bool,
	rolesToAdd, rolesToRemove []const4contactus.SpaceMemberRole,
) error {
	return ValidateSpaceMemberRoleWriteForGate("", callerRoles, targetIsCaller, rolesToAdd, rolesToRemove)
}

// containsAuthorityConferringRole reports whether any of roles confers
// authority over the space when written directly onto a contact.
func containsAuthorityConferringRole(roles []const4contactus.SpaceMemberRole) bool {
	for _, role := range roles {
		if IsAuthorityConferringSpaceMemberRole(role) {
			return true
		}
	}
	return false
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
func validateGrantableMemberRoleForGate(
	gate string,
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
	return ValidateGrantableSpaceMemberRoleForGate(gate, callerBrief.Roles, memberRole)
}

func validateGrantableMemberRole(
	callerBrief *briefs4contactus.ContactBrief,
	memberRole const4contactus.SpaceMemberRole,
) error {
	return validateGrantableMemberRoleForGate("", callerBrief, memberRole)
}

func isReusableForRequestedRoleForGate(
	gate string,
	callerBrief *briefs4contactus.ContactBrief,
	storedRole, requestedRole const4contactus.SpaceMemberRole,
) bool {
	if storedRole != requestedRole {
		return false
	}
	return validateGrantableMemberRoleForGate(gate, callerBrief, storedRole) == nil
}

func isReusableForRequestedRole(
	callerBrief *briefs4contactus.ContactBrief,
	storedRole, requestedRole const4contactus.SpaceMemberRole,
) bool {
	return isReusableForRequestedRoleForGate("", callerBrief, storedRole, requestedRole)
}

// validateClaimedMemberRoleStillGrantable is the CLAIM-side half of the cap.
//
// Invites minted before the creation-side cap existed -- InviteContactRequest
// accepted MemberRole verbatim from tag v0.63.0 onward, and the deployed pin
// carries it -- remain stored, valid and claimable. The creation-side cap
// cannot reach them. An inviter demoted since minting is the same problem from
// the other direction.
//
// So at claim time an AUTHORITY-CONFERRING stored grant is re-checked against
// the inviter's CURRENT roles in the space. Roles that confer nothing are
// deliberately left alone: they cannot escalate, and failing them closed here
// would break pending invites for no security gain (grantsSpaceUserID still
// applies its own fail-safe to unrecognised roles).
//
// The table consulted is AuthorityConferringSpaceMemberRoles, NOT the narrower
// ElevatedSpaceMemberRoles. That difference is `contributor`, and getting it
// wrong reopened D4 on this path: contributor makes canManageMembership true
// and EnsureSpaceMember honours request.Owner, so a claim that silently confers
// contributor confers the ability to mint owners. Every surface that decides
// "does holding this role confer authority?" must read the same table.
func validateClaimedMemberRoleStillGrantable(
	session SpaceContactsSession,
	inviterUserID string,
	grantedRole const4contactus.SpaceMemberRole,
) error {
	return validateClaimedMemberRoleStillGrantableForGate(session, inviterUserID, grantedRole, "")
}

func validateClaimedMemberRoleStillGrantableForGate(
	session SpaceContactsSession,
	inviterUserID string,
	grantedRole const4contactus.SpaceMemberRole,
	gate string,
) error {
	isAuthorityConferring := IsAuthorityConferringSpaceMemberRole(grantedRole)
	isReserved := contract4spaceus.IsReservedRoleForGate(gate, string(grantedRole))
	if !isAuthorityConferring && !isReserved {
		return nil
	}
	if inviterUserID == "" {
		return fmt.Errorf(
			"%w: invite grants role %q but records no inviter",
			facade.ErrForbidden, grantedRole)
	}
	// contactBriefByUserID, NOT session.GetContactBriefByUserID: the interface
	// method ranges over a Go map, so with two briefs bound to one userID it
	// answers this authority question at random. The deterministic lookup
	// returns the LEAST-authority brief, which makes the check below equivalent
	// to requiring EVERY brief bound to the inviter to still be elevated.
	_, inviterBrief := contactBriefByUserID(session, inviterUserID)
	if inviterBrief == nil {
		return fmt.Errorf(
			"%w: invite grants role %q but its inviter is no longer a contact of this space",
			facade.ErrForbidden, grantedRole)
	}
	if !HasElevatedSpaceMemberRole(inviterBrief.Roles) {
		return fmt.Errorf(
			"%w: invite grants role %q but its inviter is not a space owner, admin or creator",
			facade.ErrForbidden, grantedRole)
	}
	return nil
}

// validateClaimedRoleSetStillGrantableForGate is the second half of the claim-side cap
// and the fix for the contact-takeover bypass.
//
// validateClaimedMemberRoleStillGrantable checks only what the INVITE grants.
// That is not what the claimant ends up holding: updateContactusSpaceRecord
// binds the claimant onto the contact the invite names and PRESERVES that
// contact's existing roles, merely adding the granted one. So an invite that
// grants nothing at all still confers `owner` if it points at a contact that
// already carries `owner`.
//
// The role set that must be capped is therefore (target contact's existing
// roles ∪ granted role), not the granted role alone. Each elevated member of
// that union is re-checked against the inviter's CURRENT authority, reusing the
// same rule and the same error shapes as the single-role check.
func validateClaimedRoleSetStillGrantableForGate(
	session SpaceContactsSession,
	inviterUserID string,
	targetContactRoles []const4contactus.SpaceMemberRole,
	grantedRole const4contactus.SpaceMemberRole,
	gate string,
) error {
	resulting := make([]const4contactus.SpaceMemberRole, 0, len(targetContactRoles)+1)
	resulting = append(resulting, targetContactRoles...)
	if grantedRole != "" && !slices.Contains(resulting, grantedRole) {
		resulting = append(resulting, grantedRole)
	}
	for _, role := range resulting {
		if err := validateClaimedMemberRoleStillGrantableForGate(session, inviterUserID, role, gate); err != nil {
			return err
		}
	}
	return nil
}
