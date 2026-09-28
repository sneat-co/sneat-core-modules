// Package dal4windowus owns every storage address in the windowus module: the
// deterministic host-record id, the unguessable per-subject id, and the typed
// record entries the facade reads and writes.
//
// Every key builder here VALIDATES rather than panics. coretypes.NewSpaceKey
// panics on a malformed space id, and a request-shaped id reaching it is how a
// panic becomes a 500 on a public route.
package dal4windowus

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"fmt"
	"strings"

	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/windowus/const4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/dbo4windowus"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// subjectStateIDBytes is the entropy of an unguessable per-subject id: 160 bits
// is well past anything an attacker can enumerate against Firestore, and its
// base32 form is 32 path-safe characters.
const subjectStateIDBytes = 20

var subjectStateIDEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewWindowID returns the DETERMINISTIC id of the window record for one
// (subject, holder) pair, so that:
//
//   - a re-grant is an upsert and a double-claimed invite yields ONE window;
//   - several holders of one subject coexist without colliding.
//
// It is a hash of LENGTH-PREFIXED parts, not a "{subject}_{holder}" join: if a
// contact id may contain the separator then ("a_b","c") and ("a","b_c") map to
// the same id, and one holder's grant would silently overwrite another's.
//
// The id's existence leaks that SOME window exists for a (subject, holder) pair
// to someone who already knows both contact ids. That is accepted and recorded
// as an open question in the plan; it is materially less than the safeguarding
// state, which is why THAT document gets an unguessable id instead.
func NewWindowID(subjectContactID, holderContactID string) (string, error) {
	if err := dbo4windowus.ValidateContactID("subjectContactID", subjectContactID); err != nil {
		return "", err
	}
	if err := dbo4windowus.ValidateContactID("holderContactID", holderContactID); err != nil {
		return "", err
	}
	h := sha256.New()
	// Length prefixes make the encoding injective, which is the whole point.
	_, _ = fmt.Fprintf(h, "%d:%s:%d:%s", len(subjectContactID), subjectContactID, len(holderContactID), holderContactID)
	return hex.EncodeToString(h.Sum(nil)), nil
}

var randRead = rand.Read

// NewSubjectStateID returns an UNGUESSABLE id for a per-subject state document.
// It is deliberately not derived from the subject's contact id: a derivable
// path turns "does this child carry a safeguarding lock?" into a question
// anybody holding the contact id can ask by probing for the document.
func NewSubjectStateID() (string, error) {
	buf := make([]byte, subjectStateIDBytes)
	if _, err := randRead(buf); err != nil {
		return "", fmt.Errorf("failed to generate a subject state id: %w", err)
	}
	return strings.ToLower(subjectStateIDEncoding.EncodeToString(buf)), nil
}

// NewWindowKey builds the key of an authoritative window record in the HOST
// Space: spaces/{hostSpaceID}/ext/windows/windows/{windowID}.
func NewWindowKey(hostSpaceID coretypes.SpaceID, windowID string) (*dalrecord.Key, error) {
	return newSpaceModuleItemKey(hostSpaceID, const4windowus.WindowsCollection, "windowID", windowID)
}

// NewSubjectStateKey builds the key of a per-subject state document in the HOST
// Space: spaces/{hostSpaceID}/ext/windows/subjects/{subjectStateID}.
func NewSubjectStateKey(hostSpaceID coretypes.SpaceID, subjectStateID string) (*dalrecord.Key, error) {
	return newSpaceModuleItemKey(hostSpaceID, const4windowus.SubjectsCollection, "subjectStateID", subjectStateID)
}

// NewGrantMirrorKey builds the key of a window MIRROR in the HOLDER's home
// Space: spaces/{homeSpaceID}/ext/windows/grants/{windowID}.
//
// The mirror reuses the host record's windowID so the two converge without a
// second identity to keep in step; it lives in a DIFFERENT collection so the
// host collection's composite indexes never match a mirror.
func NewGrantMirrorKey(homeSpaceID coretypes.SpaceID, windowID string) (*dalrecord.Key, error) {
	return newSpaceModuleItemKey(homeSpaceID, const4windowus.GrantsCollection, "windowID", windowID)
}

func newSpaceModuleItemKey(
	spaceID coretypes.SpaceID,
	collection, idField, itemID string,
) (*dalrecord.Key, error) {
	if err := coretypes.ValidateSpaceID(spaceID); err != nil {
		return nil, fmt.Errorf("invalid spaceID: %w", err)
	}
	if err := dalrecord.ValidateStringID(itemID); err != nil {
		return nil, fmt.Errorf("invalid %s: %w", idField, err)
	}
	if strings.TrimSpace(itemID) != itemID || strings.ContainsAny(itemID, "/") {
		return nil, fmt.Errorf("invalid %s: %q is not one key-path segment", idField, itemID)
	}
	return dbo4spaceus.NewSpaceModuleItemKey(spaceID, const4windowus.ExtensionID, collection, itemID), nil
}
