package facade4invitus

import (
	"context"
	"slices"
	"testing"

	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
)

// moduleUserIDsUpdates returns every queued update that writes the module
// document's top-level userIDs field.
func moduleUserIDsUpdates(updates []update.Update) []update.Update {
	var found []update.Update
	for _, u := range updates {
		if p := updateFieldPath(u); len(p) == 1 && p[0] == "userIDs" {
			found = append(found, u)
		}
	}
	return found
}

func newVenueSessionWithContact(contactID string, brief *briefs4contactus.ContactBrief) *fakeSpaceContactsSession {
	session := &fakeSpaceContactsSession{
		space: dbo4spaceus.NewSpaceEntryWithDbo("venue1", &dbo4spaceus.SpaceDbo{
			SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeGroup, Title: "A venue"},
		}),
	}
	session.seedContact(contactID, brief)
	return session
}

// TestUpdateContactusSpaceRecordPersistsClaimantIntoModuleUserIDs is the
// regression test for the defect this file was added for.
//
// updateContactusSpaceRecord called session.AddSpaceModuleUserID TWICE: once
// with the result discarded, and once with the result appended. The real
// implementation is idempotent (dbmodels.WithUserIDs.AddUserID returns nil once
// the uid is present, sneat-go-core@v0.67.4 with_user_ids.go:39-45), so the
// first call performed the in-memory mutation and threw its update away, and
// the second call had nothing left to return. The module document's userIDs
// field update was therefore NEVER queued: the contact BRIEF got its userID and
// the module's userIDs list did not, in production, silently.
//
// The suite could not see it because the session double returned an update on
// every call. It now models the real idempotency, so reinstating the second
// call fails this test.
func TestUpdateContactusSpaceRecordPersistsClaimantIntoModuleUserIDs(t *testing.T) {
	const (
		uid       = "claimant-uid"
		contactID = "invitee-contact"
	)
	session := newVenueSessionWithContact(contactID,
		&briefs4contactus.ContactBrief{Names: &person.NameFields{FirstName: "Invitee"}})

	spaceMember, err := updateContactusSpaceRecord(
		context.Background(), uid, contactID, const4contactus.SpaceMemberRoleMember,
		session, newFakeMemberContact(contactID))
	require.NoError(t, err)
	require.NotNil(t, spaceMember)

	// The in-memory DBO was mutated...
	assert.Contains(t, session.SpaceModuleUserIDs(), uid,
		"the claimant must be added to the space module's in-memory userIDs")

	// ...AND the write was queued. This is the half that was missing: without a
	// queued update the mutation dies with the in-memory record.
	userIDsUpdates := moduleUserIDsUpdates(session.spaceModuleUpdates)
	require.Len(t, userIDsUpdates, 1,
		"exactly one userIDs update must be queued for the claimant"+
			" (zero = the claimant is never persisted into the module document;"+
			" two = a duplicate field path Firestore refuses)")
	assert.Equal(t, []string{uid}, userIDsUpdates[0].Value(),
		"the queued userIDs value must contain the claimant")

	// And the brief linkage that always worked still does.
	require.NotNil(t, session.Contacts()[contactID])
	assert.Equal(t, uid, session.Contacts()[contactID].UserID)

	requireNoFieldPathPrefixOrDuplicate(t, session.spaceModuleUpdates)

	t.Run("a second pass over the same session queues no second userIDs update", func(t *testing.T) {
		// Two writes of "userIDs" in one update set is the duplicate case
		// Firestore refuses, and it is the failure mode a naive "just call
		// AddSpaceModuleUserID twice" fix would produce. Idempotency is what
		// makes the single call safe, not an accident of call order.
		_, err := updateContactusSpaceRecord(
			context.Background(), uid, contactID, const4contactus.SpaceMemberRoleMember,
			session, newFakeMemberContact(contactID))
		require.NoError(t, err)
		assert.Len(t, moduleUserIDsUpdates(session.spaceModuleUpdates), 1,
			"the second pass adds nothing: the uid is already in the list, so AddUserID returns nil")

		// NOT asserted here: requireNoFieldPathPrefixOrDuplicate. A second pass
		// over the SAME session does duplicate contacts.<id>.userID, which is
		// unconditional (unlike contacts.<id>.roles, guarded by m.AddRole).
		//
		// That is a latent hazard rather than a live defect, and the reason is
		// worth writing down: the updates list is NOT shared across transaction
		// attempts. dal4spaceus.RunModuleSpaceWorkerWithUserCtx builds fresh
		// ModuleSpaceWorkerParams -- and therefore a fresh SpaceModuleUpdates
		// slice -- inside the transaction callback, once per attempt
		// (spaceus/dal4spaceus/module_space_worker.go:144-147), so a dalgo retry
		// cannot accumulate. Nothing else calls updateContactusSpaceRecord twice
		// against one session. Pinned so that if either of those facts changes,
		// the reason this was safe is on record.
		userIDLeaves := 0
		for _, u := range session.spaceModuleUpdates {
			if p := updateFieldPath(u); len(p) == 3 && p[0] == "contacts" && p[2] == "userID" {
				userIDLeaves++
			}
		}
		assert.Equal(t, 2, userIDLeaves,
			"pinning today's behaviour: contacts.<id>.userID is queued unconditionally on every pass")
	})
}

// TestUpdateContactusSpaceRecordEmitsNoFieldPathPrefix applies the structural
// guard at this facade's choke point -- the final SpaceModuleUpdates list -- for
// every role shape the claim path can take.
//
// updateContactusSpaceRecord is the ONLY producer of space-module updates in
// invitus, so this list is the complete set that reaches
// dal4spaceus.applySpaceModuleUpdates and, from there, one Firestore document
// update.
//
// It queues the leaves contacts.<id>.userID and contacts.<id>.roles, and calls
// session.AddContact, whose contactus adapter queues the WHOLE contacts.<id>
// value for a contact that is NOT already in the briefs map. Those two are
// mutually exclusive today only because this loop iterates session.Contacts()
// and can therefore never reach a contact the map does not have -- an
// invariant nothing else states, which is exactly why it is asserted here.
func TestUpdateContactusSpaceRecordEmitsNoFieldPathPrefix(t *testing.T) {
	const (
		uid       = "claimant-uid"
		contactID = "invitee-contact"
	)
	for _, role := range []const4contactus.SpaceMemberRole{
		const4contactus.SpaceMemberRoleMember,
		const4contactus.SpaceMemberRoleCustomer,
		const4contactus.SpaceMemberRoleOwner,
	} {
		t.Run(string(role), func(t *testing.T) {
			session := newVenueSessionWithContact(contactID,
				&briefs4contactus.ContactBrief{Names: &person.NameFields{FirstName: "Invitee"}})

			_, err := updateContactusSpaceRecord(
				context.Background(), uid, contactID, role, session, newFakeMemberContact(contactID))
			require.NoError(t, err)

			requireNoFieldPathPrefixOrDuplicate(t, session.spaceModuleUpdates)

			// The specific shape the guard is protecting: no whole-entry write.
			for _, u := range session.spaceModuleUpdates {
				p := updateFieldPath(u)
				assert.False(t, len(p) == 2 && p[0] == "contacts",
					"the claim path must never queue the WHOLE contacts.<id> value"+
						" alongside its own leaves: %v", p)
			}
		})
	}

	t.Run("a contact the briefs map does not have is an error, not a whole-entry write", func(t *testing.T) {
		session := newVenueSessionWithContact("someone-else", &briefs4contactus.ContactBrief{})
		_, err := updateContactusSpaceRecord(
			context.Background(), uid, contactID, const4contactus.SpaceMemberRoleMember,
			session, newFakeMemberContact(contactID))
		require.Error(t, err, "the loop cannot reach a contact that is not in the map")
		assert.Empty(t, session.spaceModuleUpdates)
	})
}

// TestUpdateContactusSpaceRecordAddsCustomerToModuleUserIDs PINS a consequence
// of fixing the discarded-update defect that the founder should rule on. It
// asserts what the code does, not what it ought to do.
//
// The founder ruling of 2026-08-19 keeps a "customer" OUT of space.userIDs,
// because that list is the read gate on the whole space subtree
// (grantsSpaceUserID / nonSpaceMemberRoles above). The MODULE document's own
// userIDs list is a second, independent read gate: firestore.rules:95-96 is
//
//	match /spaces/{space}/{document=**} {
//	    allow list, read: if isUserListedOnDoc() || isSpaceMember(database, space);
//	}
//
// and isUserListedOnDoc() is satisfied by "userIDs" in resource.data &&
// request.auth.uid in resource.data.userIDs. So a uid in the contactus module
// document's userIDs can read that document -- which holds EVERY contact brief
// in the space.
//
// updateContactusSpaceRecord adds the claimant to the module list
// UNCONDITIONALLY, without consulting grantsSpaceUserID. While the update was
// being dropped this was inert. Now that it is persisted, a customer claim
// grants module-level read that the space-level gate deliberately withholds.
//
// Narrowing it here would be guessing at policy, which this file explicitly
// forbids ("Widening authorisation is a founder decision; narrowing it by
// guessing at a role's semantics is not"), so the current answer is pinned
// instead and raised for a ruling. If the ruling is "gate it", this test flips
// to NotContains and the call site gains the same grantsSpaceUserID guard the
// space-level write already has.
func TestUpdateContactusSpaceRecordAddsCustomerToModuleUserIDs(t *testing.T) {
	const (
		uid       = "customer-uid"
		contactID = "player-contact"
	)
	session := newVenueSessionWithContact(contactID,
		&briefs4contactus.ContactBrief{Names: &person.NameFields{FirstName: "Player"}})

	_, err := updateContactusSpaceRecord(
		context.Background(), uid, contactID, const4contactus.SpaceMemberRoleCustomer,
		session, newFakeMemberContact(contactID))
	require.NoError(t, err)

	assert.NotContains(t, session.space.Data.UserIDs, uid,
		"unchanged: a customer stays out of space.userIDs (founder ruling 2026-08-19)")

	assert.True(t, slices.Contains(session.SpaceModuleUserIDs(), uid),
		"OPEN POLICY QUESTION: a customer IS added to the contactus module's userIDs,"+
			" which firestore.rules isUserListedOnDoc() turns into read of the module"+
			" document holding every contact brief in the space")
	assert.Len(t, moduleUserIDsUpdates(session.spaceModuleUpdates), 1,
		"and that is now actually persisted, where before the fix it was silently dropped")
}
