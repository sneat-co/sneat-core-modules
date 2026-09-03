package facade4invitus

import (
	"fmt"
	"strings"
	"testing"

	"github.com/dal-go/record/update"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// updateFieldPath normalises an update.Update to the field path it writes.
//
// update.ByFieldName stores a bare name in fieldName and leaves fieldPath nil,
// UNLESS the name contains a ".", in which case it is split into a fieldPath
// and fieldName stays empty (record@v0.1.3 update/update.go, ByFieldName).
// Both shapes address the same document tree, so both must be compared in the
// same space or "contacts.c1" and ["contacts" "c1" "userID"] would look
// unrelated.
func updateFieldPath(u update.Update) []string {
	if fp := u.FieldPath(); len(fp) > 0 {
		return fp
	}
	return []string{u.FieldName()}
}

// isFieldPathPrefix reports whether a is a PROPER prefix of b. Equality is not
// a prefix: duplicates are reported separately so the message says which of the
// two problems it is.
//
// The comparison is segment-wise on purpose. "contacts.c1x" shares a string
// prefix with "contacts.c1" but is not under it, and Firestore agrees.
func isFieldPathPrefix(a, b []string) bool {
	if len(a) >= len(b) {
		return false
	}
	for i, s := range a {
		if b[i] != s {
			return false
		}
	}
	return true
}

// findFieldPathPrefixOrDuplicate returns a non-nil error if updates -- a set
// destined for ONE document write -- contains a field path that is a prefix of
// another, or the same path twice.
//
// Firestore refuses both. The refusal happens CLIENT-SIDE in
// DocumentRef.Update -> checkNoDupOrPrefix, before any RPC:
//
//	field path [contacts c1] cannot be used in the same update as [contacts c1 userID]
//
// and it is order-independent: leaf-then-parent is refused exactly as
// parent-then-leaf.
//
// dalgo2memory is NOT order-independent. It rejects parent-then-leaf (`field
// path segment "c1" is not a map`) and happily ACCEPTS leaf-then-parent. So an
// in-memory suite can be entirely green on an update set Firestore will refuse
// in production. Closing that asymmetry is the whole point of checking this
// structurally, on the emitted paths, with no backend involved.
//
// The claim path is the live example. updateContactusSpaceRecord queues the
// leaves contacts.<id>.userID and contacts.<id>.roles, and also calls
// session.AddContact, whose contactus adapter queues the WHOLE contacts.<id>
// value -- but only for a contact the briefs map did not already have. Drop
// that guard, or add a second whole-brief write anywhere in the facade, and the
// claim starts emitting a path together with its own prefix.
//
// CROSS-REPO INVARIANT, enforced nowhere. The guard lives in
// contactus/backend/contactusext/invitus_contributor.go:62-101 and requires
// contactus backend >= v0.3.1; sneat-go pins v0.3.2, so production is safe
// today. But sneat-core-modules does not depend on contactus at all (the
// dependency runs the other way), so no CI in THIS repo can catch a revert of
// that guard -- every invite claim would then 500 on checkNoDupOrPrefix. This
// assertion covers the invitus half: that the facade never emits a whole-entry
// write of its own alongside the leaves.
func findFieldPathPrefixOrDuplicate(updates []update.Update) error {
	paths := make([][]string, 0, len(updates))
	for _, u := range updates {
		paths = append(paths, updateFieldPath(u))
	}
	for i, a := range paths {
		for j, b := range paths {
			if i == j {
				continue
			}
			if isFieldPathPrefix(a, b) {
				return fmt.Errorf(
					"update[%d] %q is a prefix of update[%d] %q:"+
						" Firestore refuses a field path and its own prefix in one update set"+
						" (DocumentRef.Update -> checkNoDupOrPrefix), in EITHER order; full set: %s",
					i, strings.Join(a, "."), j, strings.Join(b, "."), formatFieldPaths(paths))
			}
			if i < j && len(a) == len(b) && strings.Join(a, ".") == strings.Join(b, ".") {
				return fmt.Errorf(
					"update[%d] and update[%d] both write %q:"+
						" Firestore refuses duplicate field paths in one update set; full set: %s",
					i, j, strings.Join(a, "."), formatFieldPaths(paths))
			}
		}
	}
	return nil
}

func formatFieldPaths(paths [][]string) string {
	joined := make([]string, 0, len(paths))
	for _, p := range paths {
		joined = append(joined, strings.Join(p, "."))
	}
	return "[" + strings.Join(joined, ", ") + "]"
}

// requireNoFieldPathPrefixOrDuplicate is the STRUCTURAL assertion applied at
// this facade's choke point -- the final SpaceModuleUpdates list.
func requireNoFieldPathPrefixOrDuplicate(t *testing.T, updates []update.Update) {
	t.Helper()
	require.NoError(t, findFieldPathPrefixOrDuplicate(updates))
}

// TestFindFieldPathPrefixOrDuplicate is the guard's own self-test. An assertion
// nobody has watched fail is not an assertion, and this one is the only thing
// standing between the claim path and a Firestore-only refusal, so BOTH orders
// and the duplicate case are proven to be caught.
func TestFindFieldPathPrefixOrDuplicate(t *testing.T) {
	const contactID = "c1"
	whole := update.ByFieldPath([]string{"contacts", contactID}, "brief")
	leafUserID := update.ByFieldPath([]string{"contacts", contactID, "userID"}, "uid1")
	leafRoles := update.ByFieldPath([]string{"contacts", contactID, "roles"}, []string{"member"})
	userIDs := update.ByFieldName("userIDs", []string{"uid1"})

	t.Run("caught: whole entry BEFORE its leaf", func(t *testing.T) {
		// The only one of the two orders dalgo2memory also rejects.
		err := findFieldPathPrefixOrDuplicate([]update.Update{userIDs, whole, leafUserID})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "contacts.c1")
		assert.Contains(t, err.Error(), "contacts.c1.userID")
	})

	t.Run("caught: leaf BEFORE its whole entry", func(t *testing.T) {
		// The order dalgo2memory ACCEPTS and Firestore refuses -- the exact gap
		// this guard exists to close.
		err := findFieldPathPrefixOrDuplicate([]update.Update{userIDs, leafUserID, whole})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "is a prefix of")
	})

	t.Run("caught: exact duplicate paths", func(t *testing.T) {
		require.Error(t, findFieldPathPrefixOrDuplicate([]update.Update{leafUserID, leafUserID}))
		require.Error(t, findFieldPathPrefixOrDuplicate([]update.Update{
			userIDs,
			update.ByFieldName("userIDs", []string{"uid1", "uid2"}),
		}))
	})

	t.Run("caught: a dotted field NAME that prefixes a field PATH", func(t *testing.T) {
		// ByFieldName splits a dotted name into a fieldPath, so the two shapes
		// must be normalised into one space before comparing.
		require.Error(t, findFieldPathPrefixOrDuplicate([]update.Update{
			update.ByFieldName("contacts."+contactID, "brief"),
			leafUserID,
		}))
	})

	t.Run("passes: siblings, empty and unrelated roots", func(t *testing.T) {
		require.NoError(t, findFieldPathPrefixOrDuplicate([]update.Update{userIDs, leafUserID, leafRoles}))
		require.NoError(t, findFieldPathPrefixOrDuplicate(nil))
		require.NoError(t, findFieldPathPrefixOrDuplicate([]update.Update{userIDs}))
		require.NoError(t, findFieldPathPrefixOrDuplicate([]update.Update{
			update.ByFieldPath([]string{"contacts", "c1"}, "brief"),
			update.ByFieldPath([]string{"contacts", "c2"}, "brief"),
		}))
	})

	t.Run("passes: a shared string prefix that is not a path prefix", func(t *testing.T) {
		require.NoError(t, findFieldPathPrefixOrDuplicate([]update.Update{
			update.ByFieldPath([]string{"contacts", "c1"}, "brief"),
			update.ByFieldPath([]string{"contacts", "c1x", "userID"}, "uid1"),
		}))
	})

	// And the testify-facing wrapper works the normal way round.
	requireNoFieldPathPrefixOrDuplicate(t, []update.Update{userIDs, leafUserID, leafRoles})
}
