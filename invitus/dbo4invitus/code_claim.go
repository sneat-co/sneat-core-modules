package dbo4invitus

import (
	"time"

	"github.com/strongo/validation"
)

// CodeClaimsCollection is the subcollection of a discount code invite that
// keeps one CodeClaim per payer (D2c, approved 2026-11-20):
// ext/invitus/invites/{codeID}/claims/{payerUserID}.
const CodeClaimsCollection = "claims"

// CountedExpired is the countedStatus of a reserved claim the counting task
// found past its expiresAt: it no longer adds to reservedCount. A later
// consume or release (the claim's status changes) is counted from it.
const CountedExpired = "expired"

// CodeClaim is one use of a discount code: the shared claim object plus what
// the counting task has already added to the code's counters. A checkout
// writes it with Counted false on create and on every status change; only
// the counting task sets Counted true, CountedStatus and CountedAt.
type CodeClaim struct {
	DiscountClaim
	// Counted is true once the code's counters include Status. It is never
	// omitted, so the counting task can query counted == false through the
	// automatic single-field index.
	Counted bool `json:"counted" firestore:"counted"`
	// CountedStatus is the status the counters already include ("" for none).
	CountedStatus string     `json:"countedStatus" firestore:"countedStatus"`
	CountedAt     *time.Time `json:"countedAt,omitempty" firestore:"countedAt,omitempty"`
}

// Validate checks the claim and its counting state.
func (v CodeClaim) Validate() error {
	if v.Kind != DiscountKindCode {
		return validation.NewErrBadRecordFieldValue("kind", "a code claim is of kind code")
	}
	if err := v.DiscountClaim.Validate(); err != nil {
		return err
	}
	switch v.CountedStatus {
	case "", DiscountClaimReserved, DiscountClaimConsumed, DiscountClaimReleased, CountedExpired:
	default:
		return validation.NewErrBadRecordFieldValue("countedStatus", "unknown value")
	}
	if v.CountedStatus == DiscountClaimConsumed && v.Status != DiscountClaimConsumed {
		return validation.NewErrBadRecordFieldValue("status", "a counted consumed claim is final")
	}
	if v.CountedAt != nil && v.CountedAt.IsZero() {
		return validation.NewErrBadRecordFieldValue("countedAt", "must not be zero")
	}
	expiredHold := v.CountedStatus == CountedExpired && v.Status == DiscountClaimReserved
	if v.Counted && (v.CountedStatus != v.Status && !expiredHold || v.CountedAt == nil) {
		return validation.NewErrBadRecordFieldValue("counted", "a counted claim has countedStatus == status (or expired for a reserved one) and countedAt")
	}
	return nil
}

// CountingStatus is the status a claim counts as at now: a reserved claim
// past its expiresAt counts as CountedExpired.
func (v CodeClaim) CountingStatus(now time.Time) string {
	if v.Status == DiscountClaimReserved && !v.IsLive(now) {
		return CountedExpired
	}
	return v.Status
}

// CounterContribution is what a claim in status adds to a code's
// (reservedCount, acceptedCount): reserved (1, 0), consumed (0, 1), else
// none (released, expired, "").
func CounterContribution(status string) (reserved, accepted int) {
	switch status {
	case DiscountClaimReserved:
		return 1, 0
	case DiscountClaimConsumed:
		return 0, 1
	}
	return 0, 0
}
