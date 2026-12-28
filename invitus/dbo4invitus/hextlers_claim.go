package dbo4invitus

import (
	"regexp"
	"time"

	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/validation"
)

// HextlersClaim is a bounded private reservation and immutable acceptance
// receipt. The pending reservation has no interval. Claimed on InviteDbo
// stores the authoritative reservation commit time on acceptance.
type HextlersClaim struct {
	AttemptHash   string    `json:"attemptHash" firestore:"attemptHash"`
	UID           string    `json:"uid" firestore:"uid"`
	Space         string    `json:"space" firestore:"space"`
	ObservedAt    time.Time `json:"observedAt" firestore:"observedAt"`
	IdentityUntil time.Time `json:"identityUntil" firestore:"identityUntil"`
	SnapshotAt    time.Time `json:"snapshotAt" firestore:"snapshotAt"`
	PaidUntil     time.Time `json:"paidUntil,omitempty" firestore:"paidUntil,omitempty"`
	EarlierUntil  time.Time `json:"earlierUntil,omitempty" firestore:"earlierUntil,omitempty"`
	From          time.Time `json:"from,omitempty" firestore:"from,omitempty"`
	Until         time.Time `json:"until,omitempty" firestore:"until,omitempty"`
}

var (
	hextlersAttemptHash = regexp.MustCompile(`^[0-9a-f]{64}$`)
	hextlersClaimUID    = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
)

// HextlersClaimCutoff returns the sooner of invitation and identity expiry.
func HextlersClaimCutoff(expires, identityUntil time.Time) time.Time {
	if identityUntil.Before(expires) {
		return identityUntil
	}
	return expires
}

// HextlersClaimInterval applies one fixed grant of whole UTC days without
// overflowing the authoritative timestamp range.
func HextlersClaimInterval(at, paidUntil, earlierUntil time.Time, days int) (from, until time.Time, ok bool) {
	from = at.UTC()
	for _, horizon := range []time.Time{paidUntil, earlierUntil} {
		if horizon.After(from) {
			from = horizon.UTC()
		}
	}
	const secondsPerDay = 86400
	last := time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC).Unix()
	if !validateHextlersTimestamp(from) || days < 1 || int64(days) > (last-from.Unix())/secondsPerDay {
		return time.Time{}, time.Time{}, false
	}
	return from, from.AddDate(0, 0, days), true
}

func (v InviteDbo) validateHextlersClaim() error {
	claim := v.HostClaim
	if claim == nil {
		if v.Status == InviteStatusAccepted {
			return validation.NewErrRecordIsMissingRequiredField("hostClaim")
		}
		return nil
	}
	if !hextlersAttemptHash.MatchString(claim.AttemptHash) || !hextlersClaimUID.MatchString(claim.UID) ||
		coretypes.ValidateSpaceID(coretypes.SpaceID(claim.Space)) != nil || claim.UID == v.FromUserID {
		return validation.NewErrBadRecordFieldValue("hostClaim", "requires an exact attempt and a distinct recipient account")
	}
	cutoff := HextlersClaimCutoff(v.Expires, claim.IdentityUntil)
	if !validateHextlersTimestamp(claim.ObservedAt) || !validateHextlersTimestamp(claim.IdentityUntil) || !validateHextlersTimestamp(claim.SnapshotAt) ||
		claim.SnapshotAt.Before(v.CreatedAt) || claim.SnapshotAt.Before(claim.ObservedAt) || !claim.SnapshotAt.Before(cutoff) ||
		!claim.PaidUntil.IsZero() && !validateHextlersTimestamp(claim.PaidUntil) || !claim.EarlierUntil.IsZero() && !validateHextlersTimestamp(claim.EarlierUntil) {
		return validation.NewErrBadRecordFieldValue("hostClaim", "requires a timely identity and representable snapshot")
	}
	if _, _, ok := HextlersClaimInterval(claim.SnapshotAt, claim.PaidUntil, claim.EarlierUntil, v.GrantUnits); !ok {
		return validation.NewErrBadRecordFieldValue("hostClaim", "requires representable hosting dates")
	}
	switch v.Status {
	case InviteStatusPending, InviteStatusSent:
		if !claim.From.IsZero() || !claim.Until.IsZero() {
			return validation.NewErrBadRecordFieldValue("hostClaim", "pending attempts have no hosting dates")
		}
	case InviteStatusAccepted:
		from, until, ok := HextlersClaimInterval(v.Claimed, claim.PaidUntil, claim.EarlierUntil, v.GrantUnits)
		if !ok || v.ToUserID != claim.UID || v.Claimed.Before(claim.SnapshotAt) || !v.Claimed.Before(cutoff) ||
			!claim.From.Equal(from) || !claim.Until.Equal(until) {
			return validation.NewErrBadRecordFieldValue("hostClaim", "acceptance must match the timely reserved interval")
		}
	default:
		return validation.NewErrBadRecordFieldValue("hostClaim", "claim evidence only belongs to a pending or accepted invitation")
	}
	return nil
}
