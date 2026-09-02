// Package dbo4windowus holds the persisted shape of a Window -- a durable,
// revocable, audited grant letting one person see specified data ABOUT one
// other person inside an organisation Space they are NOT a member of.
//
// See backstage/WINDOW-MODEL.md. The one invariant this package exists to keep
// is stated on WindowDbo below and is asserted by enumeration in
// serialised_keys_test.go.
package dbo4windowus

import (
	"strings"
	"time"

	core "github.com/sneat-co/sneat-go-core"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/validation"
)

var _ core.Validatable = (*WindowDbo)(nil)

// WindowDbo is the AUTHORITATIVE window record. It lives in the HOST Space at
//
//	spaces/{hostSpaceID}/ext/windows/windows/{windowID}
//
// with windowID deterministic from (subjectContactID, holderContactID), so a
// re-grant is an upsert rather than a duplicate and several holders of one
// subject coexist without colliding.
//
// # THE READ-GATE INVARIANT
//
// The holder is deliberately NOT a member of the host Space, so neither
// Firestore membership grant (isSpaceMember on spaces/{S}.userIDs, and the
// user's own spaceIDs) reaches this document. The two grants that remain are
// properties of THIS RECORD:
//
//   - isUserListedOnDoc()   -- the document's own `userIDs` array, and
//   - sharesSpaceWithUser() -- the document's own `spaceIDs` array.
//
// So this struct carries NEITHER array and embeds NEITHER dbmodels.WithUserIDs
// NOR dbmodels.WithSpaceIDs. A `userIDs: [holderUID]` array is the idiomatic
// thing to reach for on a record that stores a holder carrying a userID, and it
// would hand the holder the very document that governs what they may see. The
// holder learns a window exists from the home-Space MIRROR, never from here.
//
// hostSpaceID / homeSpaceID are scalars, not the `spaceIDs` ARRAY the catch-all
// rule joins on, so they grant nothing. serialised_keys_test.go pins the whole
// key set so the next embedded mixin is caught too.
type WindowDbo struct {
	// HostSpaceID is the organisation Space whose data is being looked at. It
	// duplicates the record's own path on purpose: a reconciliation or erasure
	// pass reads records, not paths.
	HostSpaceID coretypes.SpaceID `json:"hostSpaceID" firestore:"hostSpaceID"`

	// SubjectContactID is the contact in the host Space the data is ABOUT.
	SubjectContactID string `json:"subjectContactID" firestore:"subjectContactID"`

	// HolderContactID is the contact in the host Space who LOOKS.
	HolderContactID string `json:"holderContactID" firestore:"holderContactID"`

	// HolderUserID is the Sneat account behind the holder contact. It is a
	// SCALAR, never a `userIDs` array -- see the read-gate invariant above. It
	// is denormalised onto the record because the authority port's only query
	// is "the caller's windows in this host Space", and answering it from the
	// record keeps every read path on the authoritative copy.
	HolderUserID string `json:"holderUserID" firestore:"holderUserID"`

	// Relation is why the holder may see the subject.
	Relation WindowRelation `json:"relation" firestore:"relation"`

	// HomeSpaceID is the holder's own Space that projections are written into.
	// It is CHOSEN, never derived: a window with no home Space is refused
	// rather than defaulted.
	HomeSpaceID coretypes.SpaceID `json:"homeSpaceID" firestore:"homeSpaceID"`

	// Scope is the allow-list of what may be seen, from a closed vocabulary.
	Scope []WindowScope `json:"scope" firestore:"scope"`

	// Status is the grant's lifecycle state.
	Status WindowStatus `json:"status" firestore:"status"`

	// GrantedAt is when the grant was recorded.
	GrantedAt time.Time `json:"grantedAt" firestore:"grantedAt"`

	// GrantedBy is the uid of whoever recorded the grant -- a host-side actor,
	// or the claiming user on the host-initiated claim path.
	GrantedBy string `json:"grantedBy" firestore:"grantedBy"`

	// ExpiresAt is optional. A zero value means the grant does not expire on a
	// clock; it still ends when the host revokes it.
	ExpiresAt time.Time `json:"expiresAt,omitempty" firestore:"expiresAt,omitempty"`
}

// Validate returns an error if the record is not valid.
//
// Every branch validates BEFORE it dereferences or before a caller can pass the
// value to a key builder that panics on a malformed id
// (coretypes.NewSpaceKey panics; ValidateSpaceID does not).
func (v *WindowDbo) Validate() error {
	if err := coretypes.ValidateSpaceID(v.HostSpaceID); err != nil {
		return validation.NewErrBadRecordFieldValue("hostSpaceID", err.Error())
	}
	if err := coretypes.ValidateSpaceID(v.HomeSpaceID); err != nil {
		return validation.NewErrBadRecordFieldValue("homeSpaceID", err.Error())
	}
	if v.HostSpaceID == v.HomeSpaceID {
		return validation.NewErrBadRecordFieldValue("homeSpaceID",
			"must differ from hostSpaceID: a window is non-member access, not membership")
	}
	if err := ValidateContactID("subjectContactID", v.SubjectContactID); err != nil {
		return err
	}
	if err := ValidateContactID("holderContactID", v.HolderContactID); err != nil {
		return err
	}
	if strings.TrimSpace(v.HolderUserID) == "" {
		return validation.NewErrRecordIsMissingRequiredField("holderUserID")
	}
	if strings.TrimSpace(v.HolderUserID) != v.HolderUserID {
		return validation.NewErrBadRecordFieldValue("holderUserID", "should not have leading or trailing spaces")
	}
	if !IsKnownWindowRelation(v.Relation) {
		return validation.NewErrBadRecordFieldValue("relation", "unknown window relation: "+string(v.Relation))
	}
	// A `self` window is the holder looking at their own data, which is only
	// coherent when the two contacts are one contact. Enforcing it here stops a
	// caller from dressing a parent grant up as a self grant.
	if v.Relation == WindowRelationSelf && v.SubjectContactID != v.HolderContactID {
		return validation.NewErrBadRecordFieldValue("holderContactID",
			"relation 'self' requires holderContactID to equal subjectContactID")
	}
	if v.Relation != WindowRelationSelf && v.SubjectContactID == v.HolderContactID {
		return validation.NewErrBadRecordFieldValue("relation",
			"holder and subject are the same contact, which is relation 'self'")
	}
	if err := ValidateWindowScopes(v.Scope); err != nil {
		return err
	}
	if !IsKnownWindowStatus(v.Status) {
		return validation.NewErrBadRecordFieldValue("status", "unknown window status: "+string(v.Status))
	}
	if v.GrantedAt.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("grantedAt")
	}
	if strings.TrimSpace(v.GrantedBy) == "" {
		return validation.NewErrRecordIsMissingRequiredField("grantedBy")
	}
	if !v.ExpiresAt.IsZero() && !v.ExpiresAt.After(v.GrantedAt) {
		return validation.NewErrBadRecordFieldValue("expiresAt", "must be after grantedAt")
	}
	return nil
}

// IsInForceAt reports whether the grant discloses anything at the given moment.
// Expiry is evaluated here rather than by each caller so a stale reader cannot
// keep an expired window alive.
func (v *WindowDbo) IsInForceAt(now time.Time) bool {
	if !v.Status.DisclosesData() {
		return false
	}
	if !v.ExpiresAt.IsZero() && !now.Before(v.ExpiresAt) {
		return false
	}
	return true
}

// GrantsScopeAt reports whether the grant is in force AND carries scope.
func (v *WindowDbo) GrantsScopeAt(now time.Time, scope WindowScope) bool {
	return v.IsInForceAt(now) && HasScope(v.Scope, scope)
}

// ValidateContactID refuses a contact id that is empty, padded, or carries a
// character that would break a Firestore document path or the deterministic
// window id. It is exported because every entry point into this module has to
// call it BEFORE building a key: the key builders panic on malformed ids, and
// this fleet has shipped that panic four times.
func ValidateContactID(field, contactID string) error {
	if contactID == "" {
		return validation.NewErrRecordIsMissingRequiredField(field)
	}
	if strings.TrimSpace(contactID) != contactID {
		return validation.NewErrBadRecordFieldValue(field, "should not have leading or trailing spaces")
	}
	// '%' is reserved because record.EscapeID percent-encodes path characters:
	// accepting it would make "a/b" and "a%2Fb" serialise to the same key-path
	// segment, which is the same ambiguity the deterministic window id avoids.
	if strings.ContainsAny(contactID, "/%\x00") {
		return validation.NewErrBadRecordFieldValue(field, "contains a character not allowed in a document path")
	}
	if strings.HasPrefix(contactID, ".") {
		return validation.NewErrBadRecordFieldValue(field, "must not start with a dot")
	}
	return nil
}
