package dbo4wallet

import (
	"time"

	"github.com/strongo/strongoapp/with"
	"github.com/strongo/validation"
)

type HoldState string

const (
	HoldStateHeld     HoldState = "held"
	HoldStateConsumed HoldState = "consumed"
	HoldStateReleased HoldState = "released"
)

type WalletHoldDbo struct {
	with.CreatedAtField
	// Reservation execution requires an exact native account incarnation and
	// mode. Optional for historical ordinary-hold callers; an unbound hold is
	// never imported into the reservation executor from UID/aggregate alone.
	AccountContinuityID string     `json:"accountContinuityID,omitempty" firestore:"accountContinuityID,omitempty"`
	PaymentMode         string     `json:"paymentMode,omitempty" firestore:"paymentMode,omitempty"`
	Scope               string     `json:"scope" firestore:"scope"`
	Amount              int        `json:"amount" firestore:"amount"`
	Ref                 string     `json:"ref,omitempty" firestore:"ref,omitempty"`
	State               HoldState  `json:"state" firestore:"state"`
	Currency            string     `json:"currency,omitempty" firestore:"currency,omitempty"`
	UpdatedAt           *time.Time `json:"updatedAt,omitempty" firestore:"updatedAt,omitempty"`
}

func (v *WalletHoldDbo) Validate() error {
	if v.Scope == "" {
		return validation.NewErrRecordIsMissingRequiredField("scope")
	}
	if err := ValidateProductSlug(v.Scope); err != nil {
		return validation.NewErrBadRecordFieldValue("scope", err.Error())
	}
	if v.Currency == "" {
		return validation.NewErrRecordIsMissingRequiredField("currency")
	}
	if !IsScopedCurrency(v.Currency) {
		return validation.NewErrBadRecordFieldValue("currency", "currency must be a valid scoped currency key")
	}
	if ScopeProduct(v.Currency) != v.Scope {
		return validation.NewErrBadRecordFieldValue("currency", "currency scope product does not match scope")
	}
	if v.Amount <= 0 {
		return validation.NewErrBadRequestFieldValue("amount", "must be positive")
	}
	switch v.State {
	case HoldStateHeld, HoldStateConsumed, HoldStateReleased:
	default:
		return validation.NewErrBadRecordFieldValue("state", "invalid hold state: "+string(v.State))
	}
	return v.CreatedAtField.Validate()
}
