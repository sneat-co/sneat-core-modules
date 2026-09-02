package dbo4windowus

import (
	"strings"
	"time"

	core "github.com/sneat-co/sneat-go-core"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/validation"
)

var _ core.Validatable = (*WindowGrantMirrorDbo)(nil)

// WindowGrantMirrorDbo is the HOME-Space mirror of one window, at
//
//	spaces/{homeSpaceID}/ext/windows/grants/{windowID}
//
// # WHY IT IS REQUIRED, NOT A CONVENIENCE
//
// Closing the second read gate means a non-member claim now leaves NO trace
// whatsoever on the user record: the host Space never appears in
// users/{uid}.spaceIDs. The mirror is therefore the ONLY way a holder learns
// that a window over their child exists at all. A build that defers it ships a
// grant nobody can see.
//
// # WHO CAN READ IT
//
// Members of the home Space, through the ordinary /spaces/{space}/{document=**}
// rule (isSpaceMember reads userIDs off the home Space document). No rules
// change, and no `userIDs` / `spaceIDs` array on this record either -- the
// membership grant is enough, and adding an array would extend the read beyond
// the home Space for no gain. sneat-firebase's emulator rules suite asserts
// this with a real read rather than an argument.
//
// It is a DERIVED copy. The host record is the single writer of truth and is
// what every read path consults before disclosing anything, so a stale mirror
// can cause a missing or lingering DISPLAY, never an unauthorised disclosure.
// The one field the family side owns is Suppressed.
type WindowGrantMirrorDbo struct {
	// WindowID is the host record's id, so the two converge without a second
	// identity to keep in step.
	WindowID string `json:"windowID" firestore:"windowID"`

	// HostSpaceID is the organisation Space the grant is over.
	HostSpaceID coretypes.SpaceID `json:"hostSpaceID" firestore:"hostSpaceID"`

	// HostSpaceTitle is the host Space's display title, copied at write time so
	// the family app can render the grant without a cross-space read it is not
	// authorised to make.
	HostSpaceTitle string `json:"hostSpaceTitle" firestore:"hostSpaceTitle"`

	// SubjectTitle is the subject's display name, copied for the same reason.
	SubjectTitle string `json:"subjectTitle" firestore:"subjectTitle"`

	// Relation is why the holder may see the subject.
	Relation WindowRelation `json:"relation" firestore:"relation"`

	// Scope is the granted allow-list, so the family surface can say what is
	// flowing rather than showing an opaque "connected".
	Scope []WindowScope `json:"scope" firestore:"scope"`

	// Status mirrors the host record's status.
	Status WindowStatus `json:"status" firestore:"status"`

	// HolderUserID identifies WHOSE grant this is.
	//
	// It is load-bearing, not decorative: a home Space may contain an
	// ex-partner or a lodger, who can already SEE the projected schedule, and
	// must not be able to cut the holder off from it. Only this uid may set
	// Suppressed. It is a scalar, never a `userIDs` array.
	HolderUserID string `json:"holderUserID" firestore:"holderUserID"`

	// Suppressed is the family side's STOP THE PROJECTION control, and the only
	// field a family-side actor ever writes. No family-side actor ever writes
	// into the host Space -- which is what keeps the closed set of privileged
	// cross-space writers unamended. Suppressing does not end the grant; ending
	// the grant is always a host-side act.
	Suppressed bool `json:"suppressed,omitempty" firestore:"suppressed,omitempty"`

	// UpdatedAt is when this derived copy was last rebuilt or suppressed.
	UpdatedAt time.Time `json:"updatedAt" firestore:"updatedAt"`
}

// Validate returns an error if the record is not valid.
func (v *WindowGrantMirrorDbo) Validate() error {
	if strings.TrimSpace(v.WindowID) == "" {
		return validation.NewErrRecordIsMissingRequiredField("windowID")
	}
	if err := coretypes.ValidateSpaceID(v.HostSpaceID); err != nil {
		return validation.NewErrBadRecordFieldValue("hostSpaceID", err.Error())
	}
	if strings.TrimSpace(v.HostSpaceTitle) == "" {
		return validation.NewErrRecordIsMissingRequiredField("hostSpaceTitle")
	}
	if strings.TrimSpace(v.SubjectTitle) == "" {
		return validation.NewErrRecordIsMissingRequiredField("subjectTitle")
	}
	if !IsKnownWindowRelation(v.Relation) {
		return validation.NewErrBadRecordFieldValue("relation", "unknown window relation: "+string(v.Relation))
	}
	if err := ValidateWindowScopes(v.Scope); err != nil {
		return err
	}
	if !IsKnownWindowStatus(v.Status) {
		return validation.NewErrBadRecordFieldValue("status", "unknown window status: "+string(v.Status))
	}
	if strings.TrimSpace(v.HolderUserID) == "" {
		return validation.NewErrRecordIsMissingRequiredField("holderUserID")
	}
	if v.UpdatedAt.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("updatedAt")
	}
	return nil
}
