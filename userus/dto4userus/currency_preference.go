package dto4userus

import (
	"strconv"
	"time"

	"github.com/crediterra/money"
	"github.com/sneat-co/sneat-core-modules/userus/internal/currencytender"
	"github.com/strongo/validation"
)

// CurrencyDefaults is the subset of a Space or user profile used for defaulting.
type CurrencyDefaults struct {
	PrimaryCurrency money.CurrencyCode `json:"primaryCurrency,omitempty"`
	CountryID       string             `json:"countryID,omitempty"`
}

// CurrencyPreference identifies the account and revision shown for confirmation.
type CurrencyPreference struct {
	CurrencyDefaults
	UserID            string             `json:"userID"`
	Revision          string             `json:"revision"`
	SuggestedCurrency money.CurrencyCode `json:"suggestedCurrency,omitempty"`
}

// SetPrimaryCurrencyRequest binds the confirmed choice to the reviewed account and revision.
type SetPrimaryCurrencyRequest struct {
	UserID           string             `json:"userID"`
	ExpectedRevision string             `json:"expectedRevision"`
	Currency         money.CurrencyCode `json:"currency"`
}

func (r SetPrimaryCurrencyRequest) Validate() error {
	if r.UserID == "" {
		return validation.NewErrRequestIsMissingRequiredField("userID")
	}
	if rev, err := strconv.Atoi(r.ExpectedRevision); err != nil || rev < 0 || strconv.Itoa(rev) != r.ExpectedRevision {
		return validation.NewErrBadRequestFieldValue("expectedRevision", "the reviewed revision is required")
	}
	if !currencytender.IsActive(r.Currency, time.Now()) {
		return validation.NewErrBadRequestFieldValue("currency", "choose a supported ISO tender currency")
	}
	return nil
}
