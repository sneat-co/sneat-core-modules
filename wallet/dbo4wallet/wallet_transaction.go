package dbo4wallet

import (
	"strconv"
	"time"

	"github.com/strongo/strongoapp/with"
	"github.com/strongo/validation"
)

//type OwnerType string
//
//const (
//	OwnerTypeUser  = OwnerType("user")
//	OwnerTypeSpace = OwnerType("space")
//)

type TransactionType string

const (
	TransactionTypeCredit TransactionType = "credit"
	TransactionTypeDebit  TransactionType = "debit"
)

const TopupOperation = "topup"

type WalletTransactionDbo struct {
	with.CreatedAtField
	RelatedTransactionID string          `json:"relatedTransactionID,omitempty" firestore:"relatedTransactionID,omitempty"`
	Type                 TransactionType `json:"type" firestore:"type"`
	Operation            string          `json:"operation" firestore:"operation"`
	Currency             string          `json:"currency" firestore:"currency"`
	// Product names the product wallet this row belongs to; empty only on
	// old rows and direct payments (which touch no wallet). Currency stays the ISO code.
	Product string `json:"product,omitempty" firestore:"product,omitempty"`
	Amount  int    `json:"amount" firestore:"amount"`
	Balance int    `json:"balance" firestore:"balance"`
	// PromoAmount is the promo part of this transaction, kept apart from the
	// paid Amount (owner, 2026-11-16): positive for a promo grant or a cancel
	// restore, negative for a purchase. VAT, withdrawal and refund logic read
	// only Amount and Balance. PromoUses names each credit and how much of it
	// moved; their total equals |PromoAmount|.
	PromoAmount int        `json:"promoAmount,omitempty" firestore:"promoAmount,omitempty"`
	PromoUses   []PromoUse `json:"promoUses,omitempty" firestore:"promoUses,omitempty"`
	//
	AppPlatform string `json:"appPlatform,omitempty" firestore:"appPlatform,omitempty"`
	AppID       string `json:"appID,omitempty" firestore:"appID,omitempty"`
	//
	InvoicePayload          string `json:"invoicePayload,omitempty" firestore:"invoicePayload,omitempty"`
	MessengerUserID         string `json:"messengerUserID,omitempty" firestore:"messengerUserID,omitempty"`
	MessengerChargeID       string `json:"messengerChargeID,omitempty" firestore:"messengerChargeID,omitempty"`
	ProviderPaymentChargeID string `json:"providerPaymentChargeID,omitempty" firestore:"providerPaymentChargeID,omitempty"`
	// PaymentMode is the provenance of the payment-provider charge that funded a
	// credit: "test" | "live" | "" (empty for legacy callers). Persisted from
	// facade4wallet.TopupUserWalletRequest.PaymentMode so every credit's origin
	// mode is auditable forever, independent of current env/config.
	PaymentMode string `json:"paymentMode,omitempty" firestore:"paymentMode,omitempty"`
	//
	IsRefunded bool       `json:"isRefunded" firestore:"isRefunded"` // intentionally do not omitempty
	RefundedAt *time.Time `json:"refundedAt,omitempty" firestore:"refundedAt,omitempty"`
}

func (v *WalletTransactionDbo) Validate() error {
	if v.Amount == 0 && v.PromoAmount == 0 {
		return validation.NewErrRecordIsMissingRequiredField("amount")
	}
	if err := v.validatePromoPart(); err != nil {
		return err
	}
	switch v.Type {
	case TransactionTypeCredit:
		if v.Amount < 0 {
			return validation.NewErrBadRecordFieldValue("amount", "negative value for credit transaction")
		}
		if v.PromoAmount < 0 {
			return validation.NewErrBadRecordFieldValue("promoAmount", "negative value for credit transaction")
		}
	case TransactionTypeDebit: // OK
		if v.Amount > 0 {
			return validation.NewErrBadRecordFieldValue("amount", "positive value for debit transaction")
		}
		if v.PromoAmount > 0 {
			return validation.NewErrBadRecordFieldValue("promoAmount", "positive value for debit transaction")
		}
	case "":
		return validation.NewErrRecordIsMissingRequiredField("type")
	}
	if err := validateOptionalProduct(v.Product); err != nil {
		return err
	}
	if !IsGameCurrency(v.Currency) { // game currencies are intentionally non-ISO
		switch currencyLength := len(v.Currency); currencyLength {
		case 0:
			return validation.NewErrRecordIsMissingRequiredField("currency")
		case 3:
			switch v.Currency {
			case // Supported currencies
				"XTR", // XTR is for Telegram stars
				"EUR",
				"USD":
			default:
				return validation.NewErrBadRecordFieldValue("currency", "unsupported value: "+v.Currency)
			}
		default:
			return validation.NewErrBadRecordFieldValue("currency", "expected to be 3 characters long, got "+strconv.Itoa(currencyLength))
		}
	}
	//switch v.Operation {
	//case TopupOperation:
	//	if v.Type == TransactionTypeDebit {
	//		return validation.NewErrBadRecordFieldValue("type|operation", "operation=topup should be a credit transaction")
	//	}
	//case "":
	//	return validation.NewErrRecordIsMissingRequiredField("operation")
	//default:
	//	return validation.NewErrBadRecordFieldValue("operation", "expected to be topup or topup")
	//}
	return v.CreatedAtField.Validate()
}

// validatePromoPart checks that the promo uses add up to |PromoAmount|.
func (v *WalletTransactionDbo) validatePromoPart() error {
	total, err := ValidatePromoUses(v.PromoUses)
	if err != nil {
		return err
	}
	magnitude := v.PromoAmount
	if magnitude < 0 {
		magnitude = -magnitude
	}
	if total != magnitude {
		return validation.NewErrBadRecordFieldValue("promoUses",
			"total "+strconv.Itoa(total)+" must equal |promoAmount| "+strconv.Itoa(magnitude))
	}
	return nil
}
