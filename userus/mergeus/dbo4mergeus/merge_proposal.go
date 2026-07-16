package dbo4mergeus

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/strongo/validation"
)

// MergeEvidenceKind describes how the merge proposal was triggered.
type MergeEvidenceKind string

const (
	// EvidenceVerifiedPhoneMatch means the wa_id (verified phone) on the new
	// WhatsApp-channel AppUser matched a verified phone on an existing AppUser.
	EvidenceVerifiedPhoneMatch MergeEvidenceKind = "verified-phone-match"
	// EvidenceUserInitiated means the user explicitly requested the merge
	// (e.g. via /link command or web settings).
	EvidenceUserInitiated MergeEvidenceKind = "user-initiated"
	// EvidenceWebSession means a Firebase-auth web session was active for both
	// identities simultaneously — the strongest automated evidence.
	EvidenceWebSession MergeEvidenceKind = "web-session"
)

// MergeProposalStatus is the lifecycle state of a MergeProposal.
type MergeProposalStatus string

const (
	MergeStatusProposed  MergeProposalStatus = "proposed"
	MergeStatusConfirmed MergeProposalStatus = "confirmed"
	MergeStatusExecuting MergeProposalStatus = "executing"
	MergeStatusExecuted  MergeProposalStatus = "executed"
	MergeStatusAborted   MergeProposalStatus = "aborted"
)

// MergeProposalDbo is the database record for an in-flight merge proposal.
//
// Deterministic ID: sorted(userA, userB) joined by ":", so at most one live
// proposal per pair can exist. Callers must use ProposalID() to derive the
// document ID before inserting.
//
// Owner rule (IDY-020, SYS-ID-030): merges are auto-proposed on verified-phone
// match and require one-tap confirmation; never silent.
type MergeProposalDbo struct {
	// UserA is the lexicographically smaller of the two user IDs.
	UserA string `json:"userA" firestore:"userA"`
	// UserB is the lexicographically larger of the two user IDs.
	UserB string `json:"userB" firestore:"userB"`

	// Evidence describes why the system or user believes these two AppUser
	// records belong to the same person.
	Evidence MergeEvidenceKind `json:"evidence" firestore:"evidence"`

	// Status is the current lifecycle state of this proposal.
	Status MergeProposalStatus `json:"status" firestore:"status"`

	// Summary is a human-readable one-liner shown in the confirmation UI,
	// e.g. "2 upcoming plans and 3 follows will move; the stricter privacy
	// settings win". Never nil for a persisted proposal.
	Summary string `json:"summary,omitempty" firestore:"summary,omitempty"`

	CreatedAt time.Time  `json:"createdAt" firestore:"createdAt"`
	DecidedAt *time.Time `json:"decidedAt,omitempty" firestore:"decidedAt,omitempty"`
}

// ProposalID returns the deterministic document ID for the given user pair.
// The ID is stable regardless of which user is A and which is B.
func ProposalID(userID1, userID2 string) string {
	ids := []string{userID1, userID2}
	sort.Strings(ids)
	return strings.Join(ids, ":")
}

// MergeProposalsCollection is the Firestore collection name.
const MergeProposalsCollection = "mergeProposals"

// Validate returns an error if the record is structurally invalid.
func (v *MergeProposalDbo) Validate() error {
	if v.UserA == "" {
		return validation.NewErrRecordIsMissingRequiredField("userA")
	}
	if v.UserB == "" {
		return validation.NewErrRecordIsMissingRequiredField("userB")
	}
	if v.UserA == v.UserB {
		return validation.NewErrBadRecordFieldValue("userB", "userA and userB must not be the same user")
	}
	if v.UserA > v.UserB {
		return validation.NewErrBadRecordFieldValue("userA",
			fmt.Sprintf("userA must be lexicographically smaller than userB; got userA=%q, userB=%q", v.UserA, v.UserB))
	}
	switch v.Evidence {
	case EvidenceVerifiedPhoneMatch, EvidenceUserInitiated, EvidenceWebSession:
	default:
		return validation.NewErrBadRecordFieldValue("evidence", "unknown evidence kind: "+string(v.Evidence))
	}
	switch v.Status {
	case MergeStatusProposed, MergeStatusConfirmed, MergeStatusExecuting, MergeStatusExecuted, MergeStatusAborted:
	default:
		return validation.NewErrBadRecordFieldValue("status", "unknown status: "+string(v.Status))
	}
	if v.CreatedAt.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("createdAt")
	}
	if v.DecidedAt != nil && v.DecidedAt.Before(v.CreatedAt) {
		return validation.NewErrBadRecordFieldValue("decidedAt", "must not be before createdAt")
	}
	return nil
}
