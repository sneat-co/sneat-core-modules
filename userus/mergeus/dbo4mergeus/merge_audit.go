package dbo4mergeus

import (
	"time"

	"github.com/strongo/validation"
)

// MergeAuditDbo is written after a merge executes successfully and is kept
// permanently for the 7-day re-split window and long-term audit trail.
//
// RekeyMap records every document that was rewritten: the outer key is the
// collection path (e.g. "userTogethered"), the inner map is oldID→newID.
// Extensions that implement MergeRekeyer populate this map during execution.
type MergeAuditDbo struct {
	// SurvivorID is the AppUser ID that survived the merge.
	SurvivorID string `json:"survivorID" firestore:"survivorID"`
	// MergedID is the AppUser ID that was tombstoned.
	MergedID string `json:"mergedID" firestore:"mergedID"`

	// RekeyMap records which documents were rewritten during the merge.
	// Key: collection path (e.g. "ext/togethered/userTogethered").
	// Value: map[oldDocumentID]newDocumentID.
	RekeyMap map[string]map[string]string `json:"rekeyMap,omitempty" firestore:"rekeyMap,omitempty"`

	// ExecutedAt is when the merge job finished successfully.
	ExecutedAt time.Time `json:"executedAt" firestore:"executedAt"`

	// BeforeStateHashes is an optional map of collection→hash of the merged
	// user's document state before rewriting, enabling diff-based audit.
	BeforeStateHashes map[string]string `json:"beforeStateHashes,omitempty" firestore:"beforeStateHashes,omitempty"`
}

// MergeAuditsCollection is the Firestore collection name.
const MergeAuditsCollection = "mergeAudits"

// Validate returns an error if the record is structurally invalid.
func (v *MergeAuditDbo) Validate() error {
	if v.SurvivorID == "" {
		return validation.NewErrRecordIsMissingRequiredField("survivorID")
	}
	if v.MergedID == "" {
		return validation.NewErrRecordIsMissingRequiredField("mergedID")
	}
	if v.SurvivorID == v.MergedID {
		return validation.NewErrBadRecordFieldValue("mergedID", "survivorID and mergedID must be different")
	}
	if v.ExecutedAt.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("executedAt")
	}
	return nil
}
