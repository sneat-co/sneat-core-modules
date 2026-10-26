package botcharges

import (
	"context"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/strongo/validation"
)

type ChargeDbo struct {
	Currency       string `json:"currency" firestore:"currency"`
	TotalAmount    int    `json:"totalAmount" firestore:"totalAmount"`
	InvoicePayload string `json:"invoicePayload" firestore:"invoicePayload"`
	//
	MessengerUserID   string `json:"messengerUserID,omitempty" firestore:"messengerUserID,omitempty"`
	MessengerChargeID string `json:"messengerChargeID,omitempty" firestore:"messengerChargeID,omitempty"`
	ProviderChargeID  string `json:"providerChargeID,omitempty" firestore:"providerChargeID,omitempty"`

	//
	UserID string `json:"userID" firestore:"userID"`
	// WalletTransactionID is a unique identifier for a transaction associated with the wallet, used for tracking and auditing.
	WalletTransactionID string     `json:"walletTransactionID,omitempty" firestore:"walletTransactionID,omitempty"`
	IsRefunded          bool       `json:"isRefunded" firestore:"isRefunded"` // intentionally do not omitempty
	RefundedAt          *time.Time `json:"refundedAt,omitempty" firestore:"refundedAt,omitempty"`
}

func (v *ChargeDbo) Validate() error {
	if strings.TrimSpace(v.Currency) == "" {
		return validation.NewErrRecordIsMissingRequiredField("currency")
	}
	if v.TotalAmount == 0 {
		return validation.NewErrRecordIsMissingRequiredField("totalAmount")
	}
	if v.MessengerChargeID == "" && v.ProviderChargeID == "" {
		return validation.NewErrRecordIsMissingRequiredField("messengerChargeID|providerChargeID")
	}
	if strings.TrimSpace(v.UserID) == "" {
		return validation.NewErrRecordIsMissingRequiredField("userID")
	}
	return nil
}

const chargesCollection = "charges"
const botPlatformsCollection = "platforms"
const botsCollection = "bots"

func newMessengerChargeKey(platform, bot, chargeID string) *dalrecord.Key {
	botPlatformKey := dalrecord.NewKeyWithParentAndID(dalrecord.NewKeyWithID("ext", "bots"), botPlatformsCollection, platform)
	botKey := dalrecord.NewKeyWithParentAndID(botPlatformKey, botsCollection, bot)
	return dalrecord.NewKeyWithParentAndID(botKey, chargesCollection, chargeID)
}

func IsProcessedCharge(ctx context.Context, tx dal.Getter, platform, bot, chargeID string) (bool, error) {
	chargeKey := newMessengerChargeKey(platform, bot, chargeID)
	return tx.Exists(ctx, chargeKey)
}

func SaveCharge(ctx context.Context, tx dal.ReadwriteTransaction, platform, bot string, charge *ChargeDbo) error {
	chargeID := charge.ProviderChargeID
	if chargeID == "" {
		// Telegram Stars have no third-party provider. Their durable,
		// refundable identifier is telegram_payment_charge_id.
		chargeID = charge.MessengerChargeID
	}
	chargeKey := newMessengerChargeKey(platform, bot, chargeID)
	record := dalrecord.NewRecordWithData(chargeKey, charge)
	return tx.Insert(ctx, record)
}
