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

}

// TestUpdateContactusSpaceRecordQueuesUserIDsOnTransactionRetry is the
// regression test for the retry half of the same defect.
//
// Appending the first call's result fixes a single attempt but NOT a retried
// transaction, because the DBO outlives the attempt while the updates slice
// does not:
//
//   - dal4spaceus.RunModuleSpaceWorkerWithUserCtx builds fresh
//     ModuleSpaceWorkerParams -- and so a fresh SpaceModuleUpdates slice --
//     inside the transaction callback, once per attempt
//     (spaceus/dal4spaceus/module_space_worker.go:144-147);
//   - but the DBO those params wrap is the `data` argument, evaluated ONCE
//     outside the transaction by the caller (dal4contactus.
//     RunContactusSpaceWorker passes new(ContactusSpaceDbo)) and rewrapped
//     unchanged every attempt (module_space_worker.go:59-71).
//
// So on attempt 2 the uid is still in the in-memory slice from attempt 1,
// AddUserID returns nil, and a result-derived update is dropped -- the ORIGINAL
// defect, reappearing under contention. The stored document does not rescue it
// either: dalgo2firestore's getter is ds.DataTo(p), which sets only fields
// PRESENT in the document, and UserIDs is `firestore:"userIDs,omitempty"`; the
// documents missing the field are exactly the ones this repair is for.
//
// resetQueuedUpdatesForRetry models precisely that split: queued updates
// cleared, DBO state kept.
func TestUpdateContactusSpaceRecordQueuesUserIDsOnTransactionRetry(t *testing.T) {
	const (
		uid       = "claimant-uid"
		contactID = "invitee-contact"
	)
	session := newVenueSessionWithContact(contactID,
		&briefs4contactus.ContactBrief{Names: &person.NameFields{FirstName: "Invitee"}})

	for attempt := 1; attempt <= 3; attempt++ {
		// What dalgo does between attempts: fresh params, same DBO.
		session.resetQueuedUpdatesForRetry()

		_, err := updateContactusSpaceRecord(
			context.Background(), uid, contactID, const4contactus.SpaceMemberRoleMember,
			session, newFakeMemberContact(contactID))
		require.NoError(t, err, "attempt %d", attempt)

		userIDsUpdates := moduleUserIDsUpdates(session.spaceModuleUpdates)
		require.Len(t, userIDsUpdates, 1,
			"attempt %d must queue the userIDs update even though the shared DBO already"+
				" carries the uid from the previous attempt -- the write is derived from"+
				" STATE, not from AddUserID's change indicator", attempt)
		assert.Equal(t, []string{uid}, userIDsUpdates[0].Value(),
			"attempt %d must write the resulting list, not a stale or empty one", attempt)
		assert.Contains(t, session.SpaceModuleUserIDs(), uid, "attempt %d", attempt)

		requireNoFieldPathPrefixOrDuplicate(t, session.spaceModuleUpdates)
	}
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

// TestUpdateContactusSpaceRecordDoesNotAddCustomerToModuleUserIDs is the
// AUTHORISATION half of this change, and the reason fixing the dropped update
// does not widen anything.
//
// The contactus module document's own userIDs is a SECOND read gate,
// independent of the space's. firestore.rules:95-96 is
//
//	match /spaces/{space}/{document=**} {
//	    allow list, read: if isUserListedOnDoc() || isSpaceMember(database, space);
//	}
//
// and isUserListedOnDoc() is satisfied by "userIDs" in resource.data &&
// request.auth.uid in resource.data.userIDs -- the userIDs of the document
// BEING READ. So a uid listed on /spaces/{S}/ext/contactus can read that
// document, which holds the space's whole contact roster: every member's names,
// dates of birth, avatars, roles and Firebase UIDs.
//
// That is exactly what the founder ruling of 2026-08-19 withholds from a
// customer at the space level ("the invitee is added as a customer, never a
// member"), so the same predicate decides both. Persisting the update WITHOUT
// this gate would have handed every customer the venue's roster -- a widening
// nobody ruled on, produced as a side effect of a bug fix.
//
// Net effect versus production: unchanged for customers (the update was being
// dropped for every role, so they were never listed), repaired for members.
func TestUpdateContactusSpaceRecordDoesNotAddCustomerToModuleUserIDs(t *testing.T) {
	const (
		uid       = "customer-uid"
		contactID = "player-contact"
	)
	session := newVenueSessionWithContact(contactID,
		&briefs4contactus.ContactBrief{Names: &person.NameFields{FirstName: "Player"}})

	_, err := updateContactusSpaceRecord(
		context.Background(), uid, contactID, const4contactus.SpaceMemberRoleCustomer,
		session, newFakeMemberContact(contactID))
	require.NoError(t, err, "a customer claim must still complete normally")

	assert.NotContains(t, session.space.Data.UserIDs, uid,
		"read gate 1 unchanged: a customer stays out of space.userIDs (founder ruling 2026-08-19)")

	assert.NotContains(t, session.SpaceModuleUserIDs(), uid,
		"read gate 2: a customer must not be listed on the contactus module document either --"+
			" isUserListedOnDoc() would turn that into read of the whole contact roster")
	assert.Empty(t, moduleUserIDsUpdates(session.spaceModuleUpdates),
		"and no userIDs write may be queued for a customer")

	// The claim still completes and the contact is still linked, so clients show
	// the invitee as joined rather than pending.
	require.NotNil(t, session.Contacts()[contactID])
	assert.Equal(t, uid, session.Contacts()[contactID].UserID)
}

// TestAppendSpaceModuleUserIDFollowsGrantsSpaceUserID pins the gate for EVERY
// role, against the same table the space-level write uses. There must not be a
// second, drifting answer to "is this role a space user?".
func TestAppendSpaceModuleUserIDFollowsGrantsSpaceUserID(t *testing.T) {
	const (
		uid       = "claimant-uid"
		contactID = "invitee-contact"
	)
	ctx := context.Background()
	roles := append([]const4contactus.SpaceMemberRole{}, const4contactus.SpaceMemberWellKnownRoles...)
	roles = append(roles, "some-product-specific-role")

	for _, role := range roles {
		t.Run(string(role), func(t *testing.T) {
			session := newVenueSessionWithContact(contactID,
				&briefs4contactus.ContactBrief{Names: &person.NameFields{FirstName: "Invitee"}})

			_, err := updateContactusSpaceRecord(
				ctx, uid, contactID, role, session, newFakeMemberContact(contactID))
			require.NoError(t, err)

			want := grantsSpaceUserID(ctx, role)
			assert.Equal(t, want, slices.Contains(session.SpaceModuleUserIDs(), uid),
				"module userIDs listing must follow grantsSpaceUserID exactly")
			assert.Equal(t, want, len(moduleUserIDsUpdates(session.spaceModuleUpdates)) == 1,
				"and the queued write must follow it too")
		})
	}
}

// TestAppendSpaceModuleUserIDIsOnceCallPerAttempt makes appendSpaceModuleUserID's
// one-call-per-attempt invariant EXECUTABLE rather than merely documented.
//
// Retry-safety was bought by making the userIDs write unconditional: the value
// is derived from state, not from AddUserID's change indicator, so it is queued
// on every attempt even when the shared DBO already carries the uid. The trade
// is that the call is no longer self-suppressing, so two calls in ONE attempt
// queue "userIDs" twice -- and Firestore refuses a duplicate field path in one
// update set (DocumentRef.Update -> checkNoDupOrPrefix), client-side, before
// any RPC.
//
// That is the right trade: the old result-derived form suppressed the second
// call, but it also suppressed the RETRY, which silently dropped the write
// altogether. A loud client-side refusal beats a silent data loss. But the
// invariant it depends on has to be enforced by something, and a sentence in a
// doc comment is not enforcement -- so this test holds the other end.
//
// Production satisfies the invariant structurally: appendSpaceModuleUserID has
// exactly one call site, inside the single `if contactID == inviteToMemberID`
// branch of updateContactusSpaceRecord's loop, which `break`s immediately
// after. Adding a second call, or removing that break, breaks this test.
func TestAppendSpaceModuleUserIDIsOnceCallPerAttempt(t *testing.T) {
	const (
		uid       = "claimant-uid"
		contactID = "invitee-contact"
	)
	ctx := context.Background()
	newSession := func() *fakeSpaceContactsSession {
		return newVenueSessionWithContact(contactID,
			&briefs4contactus.ContactBrief{Names: &person.NameFields{FirstName: "Invitee"}})
	}

	t.Run("one call per attempt is clean", func(t *testing.T) {
		session := newSession()
		appendSpaceModuleUserID(ctx, session, uid, const4contactus.SpaceMemberRoleMember)

		require.Len(t, moduleUserIDsUpdates(session.spaceModuleUpdates), 1)
		require.NoError(t, findFieldPathPrefixOrDuplicate(session.spaceModuleUpdates))
	})

	t.Run("a second call in the same attempt is a duplicate Firestore refuses", func(t *testing.T) {
		session := newSession()
		appendSpaceModuleUserID(ctx, session, uid, const4contactus.SpaceMemberRoleMember)
		appendSpaceModuleUserID(ctx, session, uid, const4contactus.SpaceMemberRoleMember)

		assert.Len(t, moduleUserIDsUpdates(session.spaceModuleUpdates), 2,
			"the write is unconditional by design, so it does not self-suppress")

		err := findFieldPathPrefixOrDuplicate(session.spaceModuleUpdates)
		require.Error(t, err,
			"the structural guard must catch a double call: Firestore refuses two writes"+
				" of the same field path in one update set")
		assert.Contains(t, err.Error(), "userIDs")
		assert.Contains(t, err.Error(), "Firestore refuses duplicate field paths")
	})

	t.Run("the real claim path calls it exactly once", func(t *testing.T) {
		// The invariant as production actually satisfies it: one call site, in a
		// loop branch that breaks immediately after.
		session := newSession()
		_, err := updateContactusSpaceRecord(
			ctx, uid, contactID, const4contactus.SpaceMemberRoleMember,
			session, newFakeMemberContact(contactID))
		require.NoError(t, err)

		assert.Len(t, moduleUserIDsUpdates(session.spaceModuleUpdates), 1)
		requireNoFieldPathPrefixOrDuplicate(t, session.spaceModuleUpdates)
	})

	t.Run("a gated role queues nothing, so two calls stay clean", func(t *testing.T) {
		// The guard returns before queueing, so the invariant is vacuous for a
		// customer -- worth pinning, because it means the duplicate hazard is
		// scoped to roles that grantsSpaceUserID admits.
		session := newSession()
		appendSpaceModuleUserID(ctx, session, uid, const4contactus.SpaceMemberRoleCustomer)
		appendSpaceModuleUserID(ctx, session, uid, const4contactus.SpaceMemberRoleCustomer)

		assert.Empty(t, moduleUserIDsUpdates(session.spaceModuleUpdates))
		require.NoError(t, findFieldPathPrefixOrDuplicate(session.spaceModuleUpdates))
	})
}
