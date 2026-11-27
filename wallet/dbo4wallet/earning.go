package dbo4wallet

import (
	"fmt"
	"strings"
	"time"

	"github.com/strongo/validation"
)

// EarningKind is what an earning is for. The kind labels the earning; it changes
// no rule: both kinds enter the user's one wallet balance, held until release
// (paymentus spec payee-payouts, REQ earning-kinds and one-balance).
type EarningKind string

const (
	// EarningKindService is pay for a unit of service the user delivered.
	EarningKindService EarningKind = "service"
	// EarningKindReferralCommission is a commission on a payment by a customer
	// the user referred, calculated after VAT (REQ commission-after-vat).
	EarningKindReferralCommission EarningKind = "referral_commission"
)

// EarningStatus is where an earning is in its life. Only held and released
// exist in slice 1. Lowering an earning that was already released and spent
// (CommittedMe MP-22) and payout returns are open owner questions: they will be
// added as new statuses or adjustment records, never by rewriting Amount.
type EarningStatus string

const (
	// EarningStatusHeld counts in WalletItem.Held: not spendable, not withdrawable.
	EarningStatusHeld EarningStatus = "held"
	// EarningStatusReleased has moved into WalletItem.Balance and EarnedIn.
	EarningStatusReleased EarningStatus = "released"
)

// MaxRateBasisPoints is a 100% commission rate.
const MaxRateBasisPoints = 10_000

const (
	// MaxEarningProductLength bounds EarningDbo.Product in bytes.
	MaxEarningProductLength = 128
	// MaxEarningProductRefLength bounds EarningDbo.ProductRef in bytes.
	MaxEarningProductRefLength = 512
)

// CanonicalTime normalizes a timestamp to Firestore's storage precision: UTC
// truncated to microseconds. Zero times stay zero.
func CanonicalTime(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC().Truncate(time.Microsecond)
}

// CanonicalTimePtr applies CanonicalTime to an optional timestamp pointer,
// returning a new copy so the caller's pointer is never mutated.
func CanonicalTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	c := CanonicalTime(*t)
	return &c
}

// CommissionAmount is base × rateBP ÷ 10,000, rounded to the nearest minor
// unit, half up. Inputs are non-negative minor units and basis points.
// Uses quotient/remainder arithmetic so baseAfterVat × rateBP cannot overflow.
func CommissionAmount(baseAfterVat, rateBP int) int {
	q := baseAfterVat / MaxRateBasisPoints
	r := baseAfterVat % MaxRateBasisPoints
	return q*rateBP + (r*rateBP+MaxRateBasisPoints/2)/MaxRateBasisPoints
}

// EarningDbo is one earning in the user's wallet: one record per earning
// (owner, 2026-11-16, "One per earning"), stored at
// users/{userID}/ext/wallet/earnings/{earningID}. Amounts are minor units.
type EarningDbo struct {
	Kind       EarningKind `json:"kind" firestore:"kind"`
	Product    string      `json:"product" firestore:"product"`
	ProductRef string      `json:"productRef" firestore:"productRef"`
	Currency   string      `json:"currency" firestore:"currency"`
	Amount     int         `json:"amount" firestore:"amount"`
	// BaseAfterVat and RateBP are set only for a referral commission: the
	// referred payment net of VAT, and the rate. Amount must equal
	// CommissionAmount(BaseAfterVat, RateBP).
	BaseAfterVat int `json:"baseAfterVat,omitempty" firestore:"baseAfterVat,omitempty"`
	RateBP       int `json:"rateBP,omitempty" firestore:"rateBP,omitempty"`

	EarnedAt   time.Time     `json:"earnedAt" firestore:"earnedAt"`
	ReleaseAt  time.Time     `json:"releaseAt" firestore:"releaseAt"`
	RecordedAt time.Time     `json:"recordedAt" firestore:"recordedAt"`
	Status     EarningStatus `json:"status" firestore:"status"`
	ReleasedAt *time.Time    `json:"releasedAt,omitempty" firestore:"releasedAt,omitempty"`
}

// SameFact reports whether two earnings describe the same reported fact. The
// recording time and the lifecycle fields are not part of the fact, so an equal
// replay is recognised after release too. Timestamps are compared at
// Firestore's microsecond precision in UTC.
func (v *EarningDbo) SameFact(o *EarningDbo) bool {
	return v.Kind == o.Kind && v.Product == o.Product && v.ProductRef == o.ProductRef &&
		v.Currency == o.Currency && v.Amount == o.Amount &&
		v.BaseAfterVat == o.BaseAfterVat && v.RateBP == o.RateBP &&
		CanonicalTime(v.EarnedAt).Equal(CanonicalTime(o.EarnedAt)) &&
		CanonicalTime(v.ReleaseAt).Equal(CanonicalTime(o.ReleaseAt))
}

func validateID(field, value string, maxLen int) error {
	if value == "" {
		return validation.NewErrRecordIsMissingRequiredField(field)
	}
	if strings.TrimSpace(value) != value {
		return validation.NewErrBadRecordFieldValue(field, "has leading or trailing spaces")
	}
	if len(value) > maxLen {
		return validation.NewErrBadRecordFieldValue(field, fmt.Sprintf("is longer than %d bytes", maxLen))
	}
	return nil
}

// Validate checks every rule that needs no other data.
func (v *EarningDbo) Validate() error {
	switch v.Kind {
	case EarningKindService, EarningKindReferralCommission:
	case "":
		return validation.NewErrRecordIsMissingRequiredField("kind")
	default:
		return validation.NewErrBadRecordFieldValue("kind", "unknown earning kind: "+string(v.Kind))
	}
	if err := validateID("product", v.Product, MaxEarningProductLength); err != nil {
		return err
	}
	if err := validateID("productRef", v.ProductRef, MaxEarningProductRefLength); err != nil {
		return err
	}
	if IsGameCurrency(v.Currency) {
		return validation.NewErrBadRecordFieldValue("currency", ErrGameCurrencyNotAllowed.Error())
	}
	if err := validateCurrencyCode(v.Currency); err != nil {
		return validation.NewErrBadRecordFieldValue("currency", err.Error())
	}
	if v.Amount <= 0 {
		return validation.NewErrBadRecordFieldValue("amount", "must be above zero")
	}
	if err := v.validateCommission(); err != nil {
		return err
	}
	if v.EarnedAt.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("earnedAt")
	}
	if v.RecordedAt.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("recordedAt")
	}
	if v.EarnedAt.After(v.RecordedAt) {
		return validation.NewErrBadRecordFieldValue("earnedAt", "is later than recordedAt")
	}
	if v.ReleaseAt.Before(v.EarnedAt) {
		return validation.NewErrBadRecordFieldValue("releaseAt", "is before earnedAt")
	}
	return v.validateStatus()
}

func (v *EarningDbo) validateCommission() error {
	if v.Kind == EarningKindService {
		if v.BaseAfterVat != 0 {
			return validation.NewErrBadRecordFieldValue("baseAfterVat", "only a referral commission has a base")
		}
		if v.RateBP != 0 {
			return validation.NewErrBadRecordFieldValue("rateBP", "only a referral commission has a rate")
		}
		return nil
	}
	if v.BaseAfterVat <= 0 {
		return validation.NewErrBadRecordFieldValue("baseAfterVat", "must be above zero")
	}
	if v.RateBP <= 0 || v.RateBP > MaxRateBasisPoints {
		return validation.NewErrBadRecordFieldValue("rateBP", "must be from 1 to 10000 basis points")
	}
	if v.Amount != CommissionAmount(v.BaseAfterVat, v.RateBP) {
		return validation.NewErrBadRecordFieldValue("amount", "must equal baseAfterVat × rateBP ÷ 10000, rounded half up")
	}
	return nil
}

func (v *EarningDbo) validateStatus() error {
	switch v.Status {
	case EarningStatusHeld:
		if v.ReleasedAt != nil {
			return validation.NewErrBadRecordFieldValue("releasedAt", "must be empty while held")
		}
	case EarningStatusReleased:
		if v.ReleasedAt == nil {
			return validation.NewErrRecordIsMissingRequiredField("releasedAt")
		}
		if v.ReleasedAt.Before(v.ReleaseAt) {
			return validation.NewErrBadRecordFieldValue("releasedAt", "is before releaseAt")
		}
	case "":
		return validation.NewErrRecordIsMissingRequiredField("status")
	default:
		return validation.NewErrBadRecordFieldValue("status", "unknown earning status: "+string(v.Status))
	}
	return nil
}
