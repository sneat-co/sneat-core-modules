package dbo4wallet

import (
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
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
	// EarningKindReferralCommission is a commission on a payment or earnings
	// attributed to a referrer.
	EarningKindReferralCommission EarningKind = "referral_commission"
)

// EarningBaseKind describes what EarningDbo.BaseMinor measures for a referral
// commission.
type EarningBaseKind string

const (
	// EarningBaseKindAfterVAT is a customer payment net of VAT.
	EarningBaseKindAfterVAT EarningBaseKind = "after_vat"
	// EarningBaseKindGrossPaid is a gross VAT-inclusive customer payment.
	EarningBaseKindGrossPaid EarningBaseKind = "gross_paid"
	// EarningBaseKindCreatorEarnings is creator earnings after VAT and split.
	EarningBaseKindCreatorEarnings EarningBaseKind = "creator_earnings"
)

// EarningStatus is where an earning is in its life. Full cancellation is
// allowed only while held (or past releaseAt while the host's global release
// switch is off). Partial adjustments and post-hold reversals are not part of
// the MVP; Amount is never rewritten.
type EarningStatus string

const (
	// EarningStatusHeld counts in WalletItem.Held: not spendable, not withdrawable.
	EarningStatusHeld EarningStatus = "held"
	// EarningStatusReleased has moved into WalletItem.Balance and EarnedIn.
	EarningStatusReleased EarningStatus = "released"
	// EarningStatusCancelled was cancelled in full before release: removed from
	// WalletItem.Held without changing Balance or EarnedIn.
	EarningStatusCancelled EarningStatus = "cancelled"
)

// MaxRateBasisPoints is a 100% commission rate.
const MaxRateBasisPoints = 10_000

// MaxEarningClockSkew is the maximum amount by which EarnedAt may exceed
// RecordedAt to tolerate clock skew between a reporting product and the wallet.
const MaxEarningClockSkew = 5 * time.Minute

const (
	// MaxEarningProductLength bounds EarningDbo.Product in bytes.
	MaxEarningProductLength = 128
	// MaxEarningProductRefLength bounds EarningDbo.ProductRef in bytes.
	MaxEarningProductRefLength = 512
	// MaxEarningCancelReasonLength bounds EarningDbo.CancelReason in bytes.
	MaxEarningCancelReasonLength = 200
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

// CommissionAmount is baseMinor × rateBP ÷ 10,000, rounded to the nearest minor
// unit, half up. Inputs are non-negative minor units and basis points.
// Uses quotient/remainder arithmetic so baseMinor × rateBP cannot overflow.
func CommissionAmount(baseMinor, rateBP int) int {
	q := baseMinor / MaxRateBasisPoints
	r := baseMinor % MaxRateBasisPoints
	return q*rateBP + (r*rateBP+MaxRateBasisPoints/2)/MaxRateBasisPoints
}

// MaxVatPercentHundredths is 100.00% in hundredths of a percent.
const MaxVatPercentHundredths = 10_000

var vatPercentPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.[0-9]{1,2})?$`)

// vatPercentHundredths parses a confirmed supplier VAT rate into hundredths of
// a percent with exact integer arithmetic (never floats). The rate is a decimal
// string with at most 2 decimals from "0" to "100" inclusive; the empty string,
// a sign, an exponent, a separator or a comma decimal are refused.
func vatPercentHundredths(percent string) (int, bool) {
	if !vatPercentPattern.MatchString(percent) {
		return 0, false
	}
	whole, frac, _ := strings.Cut(percent, ".")
	if len(whole) > 3 { // also keeps the arithmetic far from overflow
		return 0, false
	}
	n := 0
	for _, c := range whole {
		n = n*10 + int(c-'0')
	}
	n *= 100
	if frac != "" {
		n += int(frac[0]-'0') * 10
		if len(frac) == 2 {
			n += int(frac[1] - '0')
		}
	}
	if n > MaxVatPercentHundredths {
		return 0, false
	}
	return n, true
}

// CanonicalVatPercent returns the stored form of a valid rate: no trailing
// zeros, so "23.0" and "23.00" both become "23" and "13.50" becomes "13.5".
// The empty (unconfirmed) rate stays empty.
func CanonicalVatPercent(percent string) (string, error) {
	if percent == "" {
		return "", nil
	}
	h, ok := vatPercentHundredths(percent)
	if !ok {
		return "", ValidateVatPercent(percent)
	}
	whole, frac := h/100, h%100
	switch {
	case frac == 0:
		return strconv.Itoa(whole), nil
	case frac%10 == 0:
		return fmt.Sprintf("%d.%d", whole, frac/10), nil
	}
	return fmt.Sprintf("%d.%02d", whole, frac), nil
}

// VatFor validates a reported rate and returns its canonical stored form and
// the VAT on amountMinor.
func VatFor(amountMinor int, percent string) (canonical string, vatMinor int, err error) {
	if canonical, err = CanonicalVatPercent(percent); err != nil {
		return "", 0, err
	}
	return canonical, vatOf(amountMinor, canonical), nil
}

// vatOf is VatAmount for a rate already known to be valid.
func vatOf(amountMinor int, validPercent string) int {
	if validPercent == "" || amountMinor <= 0 {
		return 0
	}
	h, _ := vatPercentHundredths(validPercent)
	n := new(big.Int).Mul(big.NewInt(int64(amountMinor)), big.NewInt(int64(h)))
	n.Add(n, big.NewInt(MaxVatPercentHundredths/2))
	n.Quo(n, big.NewInt(MaxVatPercentHundredths))
	return int(n.Int64()) // at most amountMinor, so it fits
}

// ValidateVatPercent checks a request or stored supplier VAT rate: "" (the
// unconfirmed marker) or a decimal string with at most 2 decimals from 0 to 100.
func ValidateVatPercent(percent string) error {
	if percent == "" {
		return nil
	}
	if _, ok := vatPercentHundredths(percent); !ok {
		return validation.NewErrBadRecordFieldValue("vatPercent",
			"must be empty or a decimal from 0 to 100 with at most 2 decimals")
	}
	return nil
}

// VatAmount is amountMinor × vatPercent ÷ 100, rounded half up to a minor
// unit, computed once with exact arithmetic. An empty (unconfirmed) rate gives 0.
func VatAmount(amountMinor int, percent string) (int, error) {
	if err := ValidateVatPercent(percent); err != nil {
		return 0, err
	}
	return vatOf(amountMinor, percent), nil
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
	// BaseMinor, BaseKind and RateBP are set only for a referral commission:
	// the base amount, what kind of base it is, and the rate. Amount must equal
	// CommissionAmount(BaseMinor, RateBP).
	BaseMinor int             `json:"baseMinor,omitempty" firestore:"baseMinor,omitempty"`
	BaseKind  EarningBaseKind `json:"baseKind,omitempty" firestore:"baseKind,omitempty"`
	RateBP    int             `json:"rateBP,omitempty" firestore:"rateBP,omitempty"`

	// VatPercent is the supplier's confirmed VAT rate at recognition, a decimal
	// string; empty means unconfirmed (and, on a legacy earning, absent).
	// VatMinor is the supplier VAT: Amount × VatPercent ÷ 100, rounded half up.
	// Amount stays the pre-VAT earning; the Credit is Amount + VatMinor.
	VatPercent string `json:"vatPercent" firestore:"vatPercent"`
	VatMinor   int    `json:"vatMinor" firestore:"vatMinor"`

	EarnedAt     time.Time     `json:"earnedAt" firestore:"earnedAt"`
	ReleaseAt    time.Time     `json:"releaseAt" firestore:"releaseAt"`
	RecordedAt   time.Time     `json:"recordedAt" firestore:"recordedAt"`
	Status       EarningStatus `json:"status" firestore:"status"`
	ReleasedAt   *time.Time    `json:"releasedAt,omitempty" firestore:"releasedAt,omitempty"`
	CancelledAt  *time.Time    `json:"cancelledAt,omitempty" firestore:"cancelledAt,omitempty"`
	CancelReason string        `json:"cancelReason,omitempty" firestore:"cancelReason,omitempty"`
}

// Credit is what the earning moves through the wallet: the hold, the release
// into Balance and EarnedIn, and a cancellation all use it. A legacy earning
// with neither VAT field reads as unconfirmed, so its credit is Amount. No
// commission or referral base is the credit.
func (v *EarningDbo) Credit() int {
	return v.Amount + v.VatMinor
}

// SameFact reports whether two earnings describe the same reported fact. The
// recording time, the lifecycle fields and the supplier VAT (VatPercent,
// VatMinor) are not part of the fact, so an equal replay is recognised after
// release or cancellation too, and after a supplier rate change. Timestamps are
// compared at Firestore's microsecond precision in UTC.
func (v *EarningDbo) SameFact(o *EarningDbo) bool {
	return v.Kind == o.Kind && v.Product == o.Product && v.ProductRef == o.ProductRef &&
		v.Currency == o.Currency && v.Amount == o.Amount &&
		v.BaseMinor == o.BaseMinor && v.BaseKind == o.BaseKind && v.RateBP == o.RateBP &&
		CanonicalTime(v.EarnedAt).Equal(CanonicalTime(o.EarnedAt)) &&
		CanonicalTime(v.ReleaseAt).Equal(CanonicalTime(o.ReleaseAt))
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
	if err := validateRecordID("product", v.Product, MaxEarningProductLength); err != nil {
		return err
	}
	if err := validateRecordID("productRef", v.ProductRef, MaxEarningProductRefLength); err != nil {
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
	if err := v.validateVat(); err != nil {
		return err
	}
	if v.EarnedAt.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("earnedAt")
	}
	if v.RecordedAt.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("recordedAt")
	}
	if v.EarnedAt.After(v.RecordedAt.Add(MaxEarningClockSkew)) {
		return validation.NewErrBadRecordFieldValue("earnedAt", "is later than recordedAt beyond allowed clock skew")
	}
	if v.ReleaseAt.Before(v.EarnedAt) {
		return validation.NewErrBadRecordFieldValue("releaseAt", "is before earnedAt")
	}
	return v.validateStatus()
}

// ValidateVat checks the stored supplier VAT of an earning: a valid rate, a
// vatMinor equal to amount x rate, and a credit that fits an int.
func (v *EarningDbo) ValidateVat() error { return v.validateVat() }

func (v *EarningDbo) validateVat() error {
	if err := ValidateVatPercent(v.VatPercent); err != nil {
		return err
	}
	want, _ := VatAmount(v.Amount, v.VatPercent)
	if v.VatMinor != want {
		return validation.NewErrBadRecordFieldValue("vatMinor", "must equal amount × vatPercent ÷ 100, rounded half up")
	}
	if v.Amount > math.MaxInt-v.VatMinor {
		return validation.NewErrBadRecordFieldValue("vatMinor", "credit exceeds the maximum amount")
	}
	return nil
}

func (v *EarningDbo) validateCommission() error {
	if v.Kind == EarningKindService {
		if v.BaseMinor != 0 {
			return validation.NewErrBadRecordFieldValue("baseMinor", "only a referral commission has a base")
		}
		if v.BaseKind != "" {
			return validation.NewErrBadRecordFieldValue("baseKind", "only a referral commission has a baseKind")
		}
		if v.RateBP != 0 {
			return validation.NewErrBadRecordFieldValue("rateBP", "only a referral commission has a rate")
		}
		return nil
	}
	if v.BaseMinor <= 0 {
		return validation.NewErrBadRecordFieldValue("baseMinor", "must be above zero")
	}
	switch v.BaseKind {
	case EarningBaseKindAfterVAT, EarningBaseKindGrossPaid, EarningBaseKindCreatorEarnings:
	case "":
		return validation.NewErrRecordIsMissingRequiredField("baseKind")
	default:
		return validation.NewErrBadRecordFieldValue("baseKind", "unknown earning base kind: "+string(v.BaseKind))
	}
	if v.RateBP <= 0 || v.RateBP > MaxRateBasisPoints {
		return validation.NewErrBadRecordFieldValue("rateBP", "must be from 1 to 10000 basis points")
	}
	if v.Amount != CommissionAmount(v.BaseMinor, v.RateBP) {
		return validation.NewErrBadRecordFieldValue("amount", "must equal baseMinor × rateBP ÷ 10000, rounded half up")
	}
	return nil
}

func (v *EarningDbo) validateStatus() error {
	switch v.Status {
	case EarningStatusHeld:
		if v.ReleasedAt != nil {
			return validation.NewErrBadRecordFieldValue("releasedAt", "must be empty while held")
		}
		if v.CancelledAt != nil {
			return validation.NewErrBadRecordFieldValue("cancelledAt", "must be empty while held")
		}
		if v.CancelReason != "" {
			return validation.NewErrBadRecordFieldValue("cancelReason", "must be empty while held")
		}
	case EarningStatusReleased:
		if v.ReleasedAt == nil {
			return validation.NewErrRecordIsMissingRequiredField("releasedAt")
		}
		if v.ReleasedAt.Before(v.ReleaseAt) {
			return validation.NewErrBadRecordFieldValue("releasedAt", "is before releaseAt")
		}
		if v.CancelledAt != nil {
			return validation.NewErrBadRecordFieldValue("cancelledAt", "must be empty when released")
		}
		if v.CancelReason != "" {
			return validation.NewErrBadRecordFieldValue("cancelReason", "must be empty when released")
		}
	case EarningStatusCancelled:
		if v.ReleasedAt != nil {
			return validation.NewErrBadRecordFieldValue("releasedAt", "must be empty when cancelled")
		}
		if v.CancelledAt == nil || v.CancelledAt.IsZero() {
			return validation.NewErrRecordIsMissingRequiredField("cancelledAt")
		}
		if err := validateRecordID("cancelReason", v.CancelReason, MaxEarningCancelReasonLength); err != nil {
			return err
		}
	case "":
		return validation.NewErrRecordIsMissingRequiredField("status")
	default:
		return validation.NewErrBadRecordFieldValue("status", "unknown earning status: "+string(v.Status))
	}
	return nil
}
