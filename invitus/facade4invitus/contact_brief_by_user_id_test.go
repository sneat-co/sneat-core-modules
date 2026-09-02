package facade4invitus

import (
	"testing"

	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// contactPair is one (contactID, brief) fixture entry.
type contactPair struct {
	id    string
	brief *briefs4contactus.ContactBrief
}

// newSessionWithContacts builds a session double holding exactly these
// contacts, inserted in the given order.
//
// Insertion order is recorded in the test names, and the point is that it does
// NOT matter: Go randomises map iteration regardless of how a map was built, so
// both orders are equally exposed to the defect and both must give the same
// answer afterwards.
func newSessionWithContacts(pairs ...contactPair) *fakeSpaceContactsSession {
	session := &fakeSpaceContactsSession{
		space: dbo4spaceus.NewSpaceEntryWithDbo("space1", &dbo4spaceus.SpaceDbo{
			SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeGroup, Title: "A venue"},
		}),
	}
	for _, p := range pairs {
		session.seedContact(p.id, p.brief)
	}
	return session
}

// TestContactBriefByUserID pins the tie-break itself.
func TestContactBriefByUserID(t *testing.T) {
	const uid = "user-1"

	t.Run("no contacts and no match resolve to nothing", func(t *testing.T) {
		id, brief := contactBriefByUserID(newSessionWithContacts(), uid)
		assert.Empty(t, id)
		assert.Nil(t, brief)

		session := newSessionWithContacts(contactPair{"other", briefWithUserAndRoles("someone-else")})
		id, brief = contactBriefByUserID(session, uid)
		assert.Empty(t, id)
		assert.Nil(t, brief)
	})

	t.Run("an empty userID matches nothing, not an arbitrary unbound contact", func(t *testing.T) {
		// The interface method compares userID for equality, so ("") returns one
		// of however many UNBOUND contacts the space has, chosen by map order.
		session := newSessionWithContacts(
			contactPair{"unbound-1", briefWithRoles(const4contactus.SpaceMemberRoleOwner)},
			contactPair{"unbound-2", briefWithRoles(const4contactus.SpaceMemberRoleMember)},
		)
		id, brief := contactBriefByUserID(session, "")
		assert.Empty(t, id)
		assert.Nil(t, brief)

		// ...whereas the interface method it replaces does resolve one.
		interfaceID, interfaceBrief := session.GetContactBriefByUserID("")
		assert.NotEmpty(t, interfaceID, "documenting the shape being defended against")
		assert.NotNil(t, interfaceBrief)
	})

	t.Run("the single-brief case is unchanged", func(t *testing.T) {
		session := newSessionWithContacts(
			contactPair{"only", briefWithUserAndRoles(uid, const4contactus.SpaceMemberRoleOwner)},
			contactPair{"someone-else", briefWithUserAndRoles("other-uid")},
		)
		for i := 0; i < 50; i++ {
			id, brief := contactBriefByUserID(session, uid)
			require.Equal(t, "only", id)
			require.NotNil(t, brief)
		}
	})

	t.Run("least authority wins over a lexicographically smaller id", func(t *testing.T) {
		// "aaa" sorts first AND is the elevated one, so a pure id tie-break would
		// pick it -- and would hand a demoted person their old authority back.
		session := newSessionWithContacts(
			contactPair{"aaa", briefWithUserAndRoles(uid, const4contactus.SpaceMemberRoleMember, const4contactus.SpaceMemberRoleOwner)},
			contactPair{"zzz", briefWithUserAndRoles(uid, const4contactus.SpaceMemberRoleMember)},
		)
		for i := 0; i < 50; i++ {
			id, _ := contactBriefByUserID(session, uid)
			require.Equal(t, "zzz", id, "the non-elevated brief must win regardless of id order")
		}
	})

	t.Run("contributor is weighed too, below the elevated tier", func(t *testing.T) {
		// contributor is not elevated, but it IS authority-conferring
		// (AuthorityConferringSpaceMemberRoles), so a plain member beats it.
		session := newSessionWithContacts(
			contactPair{"aaa", briefWithUserAndRoles(uid, const4contactus.SpaceMemberRoleContributor)},
			contactPair{"zzz", briefWithUserAndRoles(uid, const4contactus.SpaceMemberRoleMember)},
		)
		id, _ := contactBriefByUserID(session, uid)
		assert.Equal(t, "zzz", id)
	})

	t.Run("equal authority falls back to the smallest contact id", func(t *testing.T) {
		session := newSessionWithContacts(
			contactPair{"zzz", briefWithUserAndRoles(uid, const4contactus.SpaceMemberRoleOwner)},
			contactPair{"aaa", briefWithUserAndRoles(uid, const4contactus.SpaceMemberRoleAdmin)},
			contactPair{"mmm", briefWithUserAndRoles(uid, const4contactus.SpaceMemberRoleCreator)},
		)
		for i := 0; i < 50; i++ {
			id, _ := contactBriefByUserID(session, uid)
			require.Equal(t, "aaa", id)
		}
	})

	t.Run("all bound ids are returned, ordered, and nil briefs are skipped", func(t *testing.T) {
		session := newSessionWithContacts(
			contactPair{"zzz", briefWithUserAndRoles(uid, const4contactus.SpaceMemberRoleOwner)},
			contactPair{"aaa", briefWithUserAndRoles(uid, const4contactus.SpaceMemberRoleMember)},
			contactPair{"nil-brief", nil},
			contactPair{"other", briefWithUserAndRoles("other-uid")},
		)
		assert.Equal(t, []string{"aaa", "zzz"}, contactIDsBoundToUserID(session, uid))
	})
}

// TestValidateClaimedMemberRoleStillGrantableIsDeterministic is the regression
// test for the nondeterministic authority check.
//
// The gate asks whether the INVITER still holds an elevated role. It used to
// read session.GetContactBriefByUserID, which ranges a Go map and returns the
// first match. With two briefs bound to the inviter -- a user who claimed onto
// one contact and was later linked or merged onto another, or a duplicate an
// admin created -- the gate passed or failed at random, per call, with no data
// change.
//
// Run this with -count=50: before the fix it fails within the first few
// iterations; after it, never.
func TestValidateClaimedMemberRoleStillGrantableIsDeterministic(t *testing.T) {
	const inviterUID = "inviter-uid"

	elevated := func(id string) contactPair {
		return contactPair{id, briefWithUserAndRoles(inviterUID,
			const4contactus.SpaceMemberRoleMember, const4contactus.SpaceMemberRoleOwner)}
	}
	ordinary := func(id string) contactPair {
		return contactPair{id, briefWithUserAndRoles(inviterUID, const4contactus.SpaceMemberRoleMember)}
	}

	t.Run("refused: one elevated brief and one ordinary brief", func(t *testing.T) {
		// Both insertion orders, and both id orders, so neither map construction
		// nor lexicographic luck can be what produces the answer.
		for name, pairs := range map[string][]contactPair{
			"elevated first, elevated id smaller":   {elevated("aaa"), ordinary("zzz")},
			"ordinary first, elevated id smaller":   {ordinary("zzz"), elevated("aaa")},
			"elevated first, ordinary id smaller":   {elevated("zzz"), ordinary("aaa")},
			"ordinary first, ordinary id smaller":   {ordinary("aaa"), elevated("zzz")},
			"three briefs, only the middle demoted": {elevated("aaa"), ordinary("mmm"), elevated("zzz")},
		} {
			t.Run(name, func(t *testing.T) {
				session := newSessionWithContacts(pairs...)
				for _, grantedRole := range ElevatedSpaceMemberRoles {
					err := validateClaimedMemberRoleStillGrantable(session, inviterUID, grantedRole)
					require.Error(t, err,
						"a %q grant must be refused while ANY brief bound to the inviter is not elevated:"+
							" a demotion is written to ONE contact, so accepting on the strength of an"+
							" untouched duplicate would make the demotion a no-op", grantedRole)
					require.ErrorIs(t, err, facade.ErrForbidden)
				}
			})
		}
	})

	t.Run("allowed: every brief bound to the inviter is elevated", func(t *testing.T) {
		session := newSessionWithContacts(elevated("aaa"), elevated("zzz"))
		for _, grantedRole := range ElevatedSpaceMemberRoles {
			require.NoError(t, validateClaimedMemberRoleStillGrantable(session, inviterUID, grantedRole))
		}
	})

	t.Run("refused: no brief bound to the inviter is elevated", func(t *testing.T) {
		session := newSessionWithContacts(ordinary("aaa"), ordinary("zzz"))
		err := validateClaimedMemberRoleStillGrantable(session, inviterUID, const4contactus.SpaceMemberRoleOwner)
		require.Error(t, err)
		require.ErrorIs(t, err, facade.ErrForbidden)
	})

	t.Run("unchanged: a lone elevated brief still grants", func(t *testing.T) {
		session := newSessionWithContacts(elevated("aaa"), contactPair{"other", briefWithUserAndRoles("other-uid")})
		require.NoError(t,
			validateClaimedMemberRoleStillGrantable(session, inviterUID, const4contactus.SpaceMemberRoleOwner))
	})
}

// TestValidateClaimTargetIsClaimableWithDuplicateUserIDs covers the other
// map-random reader on the claim path.
//
// The guard means "the claiming user must not already be represented by ANOTHER
// contact in this space" -- a question about the whole set, which was being
// answered from one map-random member of it. With the claimant bound to the
// target contact AND to a second one, the takeover guard admitted or refused by
// coin toss.
func TestValidateClaimTargetIsClaimableWithDuplicateUserIDs(t *testing.T) {
	const (
		uid      = "claimant-uid"
		targetID = "target-contact"
	)
	target := contactPair{targetID, briefWithUserAndRoles(uid)}
	other := contactPair{"other-contact", briefWithUserAndRoles(uid)}

	t.Run("refused whichever way the map is built", func(t *testing.T) {
		for name, pairs := range map[string][]contactPair{
			"target first": {target, other},
			"other first":  {other, target},
		} {
			t.Run(name, func(t *testing.T) {
				session := newSessionWithContacts(pairs...)
				for i := 0; i < 50; i++ {
					err := validateClaimTargetIsClaimable(session, uid, targetID)
					require.Error(t, err, "a claimant bound to a second contact must never be admitted")
					require.ErrorIs(t, err, facade.ErrForbidden)
				}
			})
		}
	})

	t.Run("unchanged: bound only to the target is fine", func(t *testing.T) {
		session := newSessionWithContacts(target)
		require.NoError(t, validateClaimTargetIsClaimable(session, uid, targetID))
	})

	t.Run("unchanged: bound to nothing is fine", func(t *testing.T) {
		session := newSessionWithContacts(contactPair{targetID, &briefs4contactus.ContactBrief{}})
		require.NoError(t, validateClaimTargetIsClaimable(session, uid, targetID))
	})
}
