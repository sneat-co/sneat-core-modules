package dbo4windowus

import (
	"strings"
	"time"

	core "github.com/sneat-co/sneat-go-core"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/validation"
)

var _ core.Validatable = (*SubjectStateDbo)(nil)

// SubjectStateDbo is per-subject host-side state: a statement about the CHILD
// rather than about one relationship, which is why it hangs off the subject and
// not off a window.
//
// It is the seat the `restricted` safeguarding lock fills. The lock's fields,
// its state machine and its "consult it ahead of any policy check" obligation
// are a later task; what belongs here, and cannot be retrofitted safely, is the
// ADDRESSING.
//
// # WHY THE ID IS NOT THE CONTACT ID
//
// The obvious placement -- spaces/{S}/ext/windows/subjects/{subjectContactID} --
// is a derivable path whose bare existence answers "does this child carry a
// safeguarding lock?". Existence-of-document is a disclosure independent of the
// document's contents, and it is exactly the disclosure the window model exists
// to prevent. So the id is unguessable (see dal4windowus.NewSubjectStateID) and
// subjectContactID is an ordinary indexed field looked up by query.
//
// Like WindowDbo, this record carries neither `userIDs` nor `spaceIDs`: the
// subject's own holders are not members of the host Space and must not reach it.
type SubjectStateDbo struct {
	// HostSpaceID is the organisation Space this state belongs to.
	HostSpaceID coretypes.SpaceID `json:"hostSpaceID" firestore:"hostSpaceID"`

	// SubjectContactID is the contact this state is about. It is an INDEXED
	// FIELD, never the document id.
	SubjectContactID string `json:"subjectContactID" firestore:"subjectContactID"`

	// CreatedAt records when the subject state document was first created.
	CreatedAt time.Time `json:"createdAt" firestore:"createdAt"`

	// CreatedBy is the uid of the host-side actor who created it.
	CreatedBy string `json:"createdBy" firestore:"createdBy"`
}

// Validate returns an error if the record is not valid.
func (v *SubjectStateDbo) Validate() error {
	if err := coretypes.ValidateSpaceID(v.HostSpaceID); err != nil {
		return validation.NewErrBadRecordFieldValue("hostSpaceID", err.Error())
	}
	if err := ValidateContactID("subjectContactID", v.SubjectContactID); err != nil {
		return err
	}
	if v.CreatedAt.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("createdAt")
	}
	if strings.TrimSpace(v.CreatedBy) == "" {
		return validation.NewErrRecordIsMissingRequiredField("createdBy")
	}
	return nil
}
