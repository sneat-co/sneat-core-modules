package facade4invitus

import (
	"slices"
	"strings"

	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
)

// contactIDsBoundToUserID returns the ids of EVERY contact brief in the space
// whose userID is userID, ordered by the tie-break documented on
// contactBriefByUserID.
//
// More than one is not a theoretical shape. A space accumulates duplicate
// bindings the ordinary way: a user claims an invite onto one contact and is
// later linked or merged onto another, or an admin creates a second contact for
// the same person. Nothing in contactus enforces uniqueness of
// contacts.<id>.userID.
//
// An EMPTY userID matches nothing. The interface method it replaces compares
// userID for equality, so GetContactBriefByUserID("") returns an arbitrary
// UNBOUND contact -- one of possibly hundreds, chosen by map order. Every
// caller here means "the contact of this signed-in user", so "no user" must
// resolve to "no contact" rather than to a random stranger's brief.
func contactIDsBoundToUserID(session SpaceContactsSession, userID string) []string {
	if userID == "" {
		return nil
	}
	contacts := session.Contacts()
	ids := make([]string, 0, 1)
	for id, brief := range contacts {
		if brief != nil && brief.UserID == userID {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, func(a, b string) int {
		return compareContactBriefsByAuthority(contacts[a], a, contacts[b], b)
	})
	return ids
}

// compareContactBriefsByAuthority orders two briefs LEAST-AUTHORITY FIRST, then
// by contact id. See contactBriefByUserID for why that is the safe direction.
func compareContactBriefsByAuthority(
	a *briefs4contactus.ContactBrief, aID string,
	b *briefs4contactus.ContactBrief, bID string,
) int {
	if c := compareBool(HasElevatedSpaceMemberRole(a.Roles), HasElevatedSpaceMemberRole(b.Roles)); c != 0 {
		return c
	}
	if c := compareBool(HasSpaceManagementAuthority(a.Roles), HasSpaceManagementAuthority(b.Roles)); c != 0 {
		return c
	}
	return strings.Compare(aID, bID)
}

// compareBool orders false before true.
func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case !a:
		return -1
	default:
		return 1
	}
}

// contactBriefByUserID resolves userID to ONE contact brief, DETERMINISTICALLY.
//
// # The defect
//
// SpaceContactsSession.GetContactBriefByUserID is implemented by ranging over a
// Go map and returning the first match:
//
//	// sneat-ext-contracts/contactus@v0.12.4
//	// contactusmodels/briefs4contactus/with_contact_briefs.go:57-63
//	func (v *WithContactsBase[T]) GetContactBriefByUserID(userID string) (id string, contactBrief T) {
//	    for k, c := range v.Contacts {
//	        if c.GetUserID() == userID {
//	            return k, c
//	        }
//	    }
//	    return id, contactBrief
//	}
//
// (the contactus adapter at backend/contactusext/invitus_contributor.go:58-60
// forwards straight to it, and WithMultiSpaceContacts.GetContactBriefByUserID
// at with_contacts.go:145-152 has the same shape).
//
// Go randomises map iteration order, so when two briefs in one space carry the
// same userID the answer is a coin toss -- on every call, in one process, with
// no data change. invitus feeds that answer into authority checks:
// validateClaimedMemberRoleStillGrantable asks whether the INVITER still holds
// an elevated role, and the two creation-side caps ask the same of the CALLER.
// A caller with one elevated brief and one ordinary brief therefore passed or
// failed at random.
//
// # The tie-break, and why it is this one
//
// Prefer the brief that confers the LEAST authority: one holding no elevated
// role (owner/admin/creator) beats one that does; then one holding no
// space-management authority (which additionally counts contributor) beats one
// that does; remaining ties go to the lexicographically smallest contact id, so
// the result is total and stable.
//
// Every consumer here asks a yes/no question of the form "does this PERSON
// still hold authority over this space?", and every one of them fails CLOSED by
// design (see ValidateGrantableSpaceMemberRole). Least-authority-first makes
// the single-brief answer identical to asking the question of ALL the person's
// briefs and requiring unanimity: if the weakest brief is elevated, every brief
// is.
//
// The alternatives are each unsafe here:
//
//   - MOST authority, or the union of the roles: a demotion is applied to ONE
//     contact document (contactus update_contact writes contacts.<id>.roles for
//     a single id), so demoting a person who has two briefs leaves the other
//     one untouched. Under either of those rules the demotion silently fails to
//     revoke anything and the demoted inviter keeps looking elevated -- the
//     precise escalation this ordering exists to prevent.
//   - "prefer the brief whose id equals the userID" (a self-contact
//     convention): contactus does not mint contact ids from user ids on this
//     path, so the rule is usually vacuous -- and where it is not, it hands the
//     decision to whichever brief happens to be named that way, which is not
//     the same as whichever brief is still authorised.
//
// What least-authority-first costs is availability, never safety: a person with
// a stale non-elevated duplicate is refused an elevated grant they might be
// entitled to. That is recoverable (delete the duplicate, or re-mint the
// invite), it is loud, and it is strictly better than the alternative failure,
// which is silent and unrecoverable. It is also not a behaviour anyone can have
// been relying on: today that case already refuses about half the time.
//
// The single-brief case -- every space, essentially always -- is unchanged.
func contactBriefByUserID(
	session SpaceContactsSession, userID string,
) (id string, brief *briefs4contactus.ContactBrief) {
	ids := contactIDsBoundToUserID(session, userID)
	if len(ids) == 0 {
		return "", nil
	}
	return ids[0], session.Contacts()[ids[0]]
}
