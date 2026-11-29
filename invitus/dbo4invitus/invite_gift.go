package dbo4invitus

import (
	"fmt"

	"github.com/strongo/validation"
)

const (
	// InviteGiftCurrencyEUR is the only currency currently allowed on an InviteGift.
	InviteGiftCurrencyEUR = "EUR"
	// MaxInviteGiftAmountMinor caps an InviteGift at €100.00 (10000 minor units).
	MaxInviteGiftAmountMinor = 10000
	// MaxInviteGiftExpiresDays caps an InviteGift credit expiry at 365 days (0 = never expires).
	MaxInviteGiftExpiresDays = 365
)

// InviteGift is an optional wallet promo credit granted once to each person
// who accepts a generic-claimable product-owned mass invite.
type InviteGift struct {
	Currency    string `json:"currency" firestore:"currency"`
	AmountMinor int    `json:"amountMinor" firestore:"amountMinor"`
	ExpiresDays int    `json:"expiresDays,omitempty" firestore:"expiresDays,omitempty"`
}

// Validate checks the InviteGift shape and bounds.
func (v InviteGift) Validate() error {
	if v.Currency != InviteGiftCurrencyEUR {
		return validation.NewErrBadRecordFieldValue("gift.currency", "only EUR is supported")
	}
	if v.AmountMinor < 1 || v.AmountMinor > MaxInviteGiftAmountMinor {
		return validation.NewErrBadRecordFieldValue("gift.amountMinor",
			fmt.Sprintf("must be between 1 and %d", MaxInviteGiftAmountMinor))
	}
	if v.ExpiresDays < 0 || v.ExpiresDays > MaxInviteGiftExpiresDays {
		return validation.NewErrBadRecordFieldValue("gift.expiresDays",
			fmt.Sprintf("must be between 0 and %d", MaxInviteGiftExpiresDays))
	}
	return nil
}

// CommittedMeProductID is the wallet product of the CommittedMe invite target types.
const CommittedMeProductID = "committedme"

// GiftTargetProduct names the wallet product a gift on an invite of targetType
// is credited to (the same slugs as the wallet products), or "" when that
// target type can not carry a gift. It derives the product from the target
// type, so no field is stored.
func GiftTargetProduct(targetType string) string {
	switch targetType {
	case TargetTypeCMReferral, TargetTypeCMGroup, TargetTypeCMVoucher:
		return CommittedMeProductID
	case TargetTypeQnAStageGuest:
		return QnAStageProductID
	}
	return ""
}

// validateGift checks that this invite is allowed to carry a gift and that the
// gift itself is valid.
func (v InviteDbo) validateGift() error {
	if v.Type != InviteTypeMass {
		return validation.NewErrBadRecordFieldValue("gift", "only a mass invite can carry a gift")
	}
	if GiftTargetProduct(v.TargetType) == "" {
		return validation.NewErrBadRecordFieldValue("gift", fmt.Sprintf("targetType %q can not carry a gift", v.TargetType))
	}
	// An unlimited link would be a bearer token for money: anyone holding it
	// could collect the gift on as many accounts as they create.
	if v.Limit < 1 {
		return validation.NewErrBadRecordFieldValue("limit", "a gifted invite must have a limit of at least 1")
	}
	return v.Gift.Validate()
}
