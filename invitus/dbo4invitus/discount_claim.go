package dbo4invitus

import (
	"regexp"
	"strings"
	"time"

	"github.com/strongo/validation"
)

// AMAStage first-purchase discount target types (storage D1 and D2, approved
// 2026-11-20). Both are product-owned, PIN-less, spaceless mass invites.
const (
	// TargetTypeAMAStageVoucher is a one-time €15 gift voucher.
	// TargetIDs = [inviterUserID, "YYYY-MM"] (the UTC month it was minted).
	TargetTypeAMAStageVoucher = "amastage_voucher"
	// TargetTypeAMAStageDiscountCode is a reusable public €10 give-away code.
	// TargetIDs = [creatorUserID, source].
	TargetTypeAMAStageDiscountCode = "amastage_discount_code"
	// DiscountTargetIDsCount is the exact number of TargetIDs of both.
	DiscountTargetIDsCount = 2
	// AMAStageProductID is the product that owns both target types.
	AMAStageProductID = "amastage"
)

// Discount ID shapes: [A-Z2-9], 10 characters for a voucher, 8 for a code.
const (
	VoucherIDLength      = 10
	DiscountCodeIDLength = 8
)

var (
	voucherIDPattern      = regexp.MustCompile(`^[A-Z2-9]{10}$`)
	discountCodeIDPattern = regexp.MustCompile(`^[A-Z2-9]{8}$`)
	voucherMonthPattern   = regexp.MustCompile(`^[0-9]{4}-(0[1-9]|1[0-2])$`)
	// DiscountSourcePattern is the source tag of a discount code, the same
	// shape as a referral code's source.
	DiscountSourcePattern = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
)

// IsVoucherID reports whether id has the shape of a voucher ID.
func IsVoucherID(id string) bool { return voucherIDPattern.MatchString(id) }

// IsDiscountCodeID reports whether id has the shape of a discount code ID.
func IsDiscountCodeID(id string) bool { return discountCodeIDPattern.MatchString(id) }

// IsDiscountInviteID reports whether id has the shape of a voucher or code ID.
func IsDiscountInviteID(id string) bool { return IsVoucherID(id) || IsDiscountCodeID(id) }

// DiscountTargetProduct names the product owning a discount target type, or
// "" when targetType is not a discount type.
func DiscountTargetProduct(targetType string) string {
	switch targetType {
	case TargetTypeAMAStageVoucher, TargetTypeAMAStageDiscountCode:
		return AMAStageProductID
	}
	return ""
}

// IsDiscountProduct reports whether productID owns discount target types.
func IsDiscountProduct(productID string) bool { return productID == AMAStageProductID }

// Discount claim kinds.
const (
	DiscountKindVoucher = "voucher"
	DiscountKindCode    = "code"
)

// Discount claim rails.
const (
	DiscountRailDirect = "direct"
	DiscountRailHosted = "hosted"
)

// Discount claim statuses.
const (
	DiscountClaimReserved = "reserved"
	DiscountClaimConsumed = "consumed"
	DiscountClaimReleased = "released"
)

// DiscountChannel is the paid channel: a platform and its immutable channel ID.
type DiscountChannel struct {
	Platform  string `json:"platform" firestore:"platform"`
	ChannelID string `json:"channelID" firestore:"channelID"`
}

// DiscountClaim is the shared claim object of a first-purchase discount,
// stored with identical field names on the voucher invite (D1), the user's
// product record (D3) and the channel record (D4).
type DiscountClaim struct {
	Kind           string          `json:"kind" firestore:"kind"`
	CodeID         string          `json:"codeID" firestore:"codeID"`
	ReferrerUserID string          `json:"referrerUserID" firestore:"referrerUserID"`
	PayerUserID    string          `json:"payerUserID" firestore:"payerUserID"`
	Channel        DiscountChannel `json:"channel" firestore:"channel"`
	SpaceID        string          `json:"spaceID" firestore:"spaceID"`
	AmountOffMinor int64           `json:"amountOffMinor" firestore:"amountOffMinor"`
	ListMinor      int64           `json:"listMinor" firestore:"listMinor"`
	PaidMinor      int64           `json:"paidMinor" firestore:"paidMinor"`
	Units          int             `json:"units" firestore:"units"`
	Rail           string          `json:"rail" firestore:"rail"`
	ChargeRef      string          `json:"chargeRef" firestore:"chargeRef"`
	Status         string          `json:"status" firestore:"status"`
	ReservedAt     time.Time       `json:"reservedAt" firestore:"reservedAt"`
	ExpiresAt      time.Time       `json:"expiresAt" firestore:"expiresAt"`
	ConsumedAt     *time.Time      `json:"consumedAt,omitempty" firestore:"consumedAt,omitempty"`
	ReleasedAt     *time.Time      `json:"releasedAt,omitempty" firestore:"releasedAt,omitempty"`
}

// IsLive reports whether the claim still holds its discount at now: it is
// consumed, or reserved with expiresAt after now. Anything else is free.
func (v *DiscountClaim) IsLive(now time.Time) bool {
	if v == nil {
		return false
	}
	return v.Status == DiscountClaimConsumed || v.Status == DiscountClaimReserved && v.ExpiresAt.After(now)
}

// Validate checks the claim's fields and their consistency with its status.
func (v DiscountClaim) Validate() error {
	switch v.Kind {
	case DiscountKindVoucher:
		if !IsVoucherID(v.CodeID) {
			return validation.NewErrBadRecordFieldValue("codeID", "is not a voucher ID")
		}
	case DiscountKindCode:
		if !IsDiscountCodeID(v.CodeID) {
			return validation.NewErrBadRecordFieldValue("codeID", "is not a discount code ID")
		}
	default:
		return validation.NewErrBadRecordFieldValue("kind", "must be voucher or code")
	}
	for _, f := range [...]struct{ name, value string }{
		{"referrerUserID", v.ReferrerUserID}, {"payerUserID", v.PayerUserID},
		{"channel.platform", v.Channel.Platform}, {"channel.channelID", v.Channel.ChannelID},
		{"spaceID", v.SpaceID}, {"chargeRef", v.ChargeRef},
	} {
		if strings.TrimSpace(f.value) == "" {
			return validation.NewErrRecordIsMissingRequiredField(f.name)
		} else if strings.TrimSpace(f.value) != f.value {
			return validation.NewErrBadRecordFieldValue(f.name, "should not have leading or trailing spaces")
		}
	}
	if v.ReferrerUserID == v.PayerUserID {
		return validation.NewErrBadRecordFieldValue("payerUserID", "the payer can not be the referrer")
	}
	if v.AmountOffMinor <= 0 || v.ListMinor <= 0 || v.AmountOffMinor >= v.ListMinor {
		return validation.NewErrBadRecordFieldValue("amountOffMinor", "must be positive and below a positive listMinor")
	}
	if v.PaidMinor != v.ListMinor-v.AmountOffMinor {
		return validation.NewErrBadRecordFieldValue("paidMinor", "must equal listMinor - amountOffMinor")
	}
	if v.Units < 1 {
		return validation.NewErrBadRecordFieldValue("units", "must be at least 1")
	}
	switch v.Rail {
	case DiscountRailDirect, DiscountRailHosted:
	default:
		return validation.NewErrBadRecordFieldValue("rail", "must be direct or hosted")
	}
	if v.ReservedAt.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("reservedAt")
	}
	if !v.ExpiresAt.After(v.ReservedAt) {
		return validation.NewErrBadRecordFieldValue("expiresAt", "must be after reservedAt")
	}
	switch v.Status {
	case DiscountClaimReserved:
		if v.ConsumedAt != nil || v.ReleasedAt != nil {
			return validation.NewErrBadRecordFieldValue("status", "a reserved claim is neither consumed nor released")
		}
	case DiscountClaimConsumed:
		if v.ConsumedAt == nil || v.ConsumedAt.IsZero() || v.ReleasedAt != nil {
			return validation.NewErrBadRecordFieldValue("consumedAt", "a consumed claim has consumedAt only")
		}
	case DiscountClaimReleased:
		if v.ReleasedAt == nil || v.ReleasedAt.IsZero() || v.ConsumedAt != nil {
			return validation.NewErrBadRecordFieldValue("releasedAt", "a released claim has releasedAt only")
		}
	default:
		return validation.NewErrBadRecordFieldValue("status", "must be reserved, consumed or released")
	}
	return nil
}

// DiscountExpired reports whether a discount invite is past its expiry at
// now, i.e. at or after DiscountEnd. A voucher without an expiry is invalid,
// so it counts as expired; a code has no expiry unless one is set.
func (v InviteDbo) DiscountExpired(now time.Time) bool {
	if v.Expires.IsZero() {
		return v.TargetType == TargetTypeAMAStageVoucher
	}
	return !now.Before(v.DiscountEnd())
}

// DiscountEnd is the exclusive end of a discount invite: Expires stores the
// last whole second it is usable in (a November voucher's is
// 2026-12-31T23:59:59Z, storage r3), so the end is one second later and that
// whole second is usable.
func (v InviteDbo) DiscountEnd() time.Time { return v.Expires.Add(time.Second) }

// validateDiscountInvite checks what both discount invite types share: a
// PIN-less, spaceless mass invite naming its creator first, granting no role.
func (v InviteDbo) validateDiscountInvite() error {
	if v.Type != InviteTypeMass {
		return validation.NewErrBadRecordFieldValue("type", "a discount invite must be a mass invite")
	}
	if v.Pin != "" {
		return validation.NewErrBadRecordFieldValue("pin", "a discount invite must not have a PIN")
	}
	if len(v.TargetIDs) != DiscountTargetIDsCount {
		return validation.NewErrBadRecordFieldValue("targetIDs", "a discount invite needs exactly 2 target IDs")
	}
	if v.TargetIDs[0] != v.FromUserID {
		return validation.NewErrBadRecordFieldValue("targetIDs", "the first target ID must be the invite's creator")
	}
	if v.SpaceID != "" || len(v.Roles) > 0 || v.MemberRole != "" {
		return validation.NewErrBadRecordFieldValue("spaceID", "a discount invite is spaceless and grants no role")
	}
	if v.TargetType == TargetTypeAMAStageVoucher {
		return v.validateVoucher()
	}
	return v.validateDiscountCode()
}

func (v InviteDbo) validateVoucher() error {
	if !voucherMonthPattern.MatchString(v.TargetIDs[1]) {
		return validation.NewErrBadRecordFieldValue("targetIDs", "a voucher's second target ID is its UTC month YYYY-MM")
	}
	if v.Limit != 1 {
		return validation.NewErrBadRecordFieldValue("limit", "a voucher is single use (limit 1)")
	}
	if v.Expires.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("expires")
	}
	if v.ReservedCount != 0 {
		return validation.NewErrBadRecordFieldValue("reservedCount", "a voucher keeps its claim, not counters")
	}
	consumed := v.DiscountClaim != nil && v.DiscountClaim.Status == DiscountClaimConsumed
	if (v.Status == InviteStatusAccepted) != consumed {
		return validation.NewErrBadRecordFieldValue("status", "a voucher is accepted exactly when its claim is consumed")
	}
	if v.DiscountClaim != nil {
		if v.DiscountClaim.Kind != DiscountKindVoucher {
			return validation.NewErrBadRecordFieldValue("discountClaim.kind", "a voucher's claim is of kind voucher")
		}
		if v.DiscountClaim.ReferrerUserID != v.FromUserID {
			return validation.NewErrBadRecordFieldValue("discountClaim.referrerUserID", "a voucher's referrer is its inviter")
		}
		if err := v.DiscountClaim.Validate(); err != nil {
			return validation.NewErrBadRecordFieldValue("discountClaim", err.Error())
		}
	}
	return nil
}

func (v InviteDbo) validateDiscountCode() error {
	if !DiscountSourcePattern.MatchString(v.TargetIDs[1]) {
		return validation.NewErrBadRecordFieldValue("targetIDs", "a discount code's source must be 1-32 characters of [a-z0-9_-]")
	}
	if v.Limit != 0 {
		return validation.NewErrBadRecordFieldValue("limit", "a discount code has no limit")
	}
	if v.DiscountClaim != nil {
		return validation.NewErrBadRecordFieldValue("discountClaim", "a discount code keeps no claim")
	}
	if v.Status == InviteStatusAccepted || len(v.AcceptedByUserIDs) > 0 {
		return validation.NewErrBadRecordFieldValue("status", "a discount code is never accepted: its uses are claims")
	}
	return nil
}
