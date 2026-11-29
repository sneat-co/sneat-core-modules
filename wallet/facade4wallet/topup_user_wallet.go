package facade4wallet

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/botcharges"
	"github.com/sneat-co/sneat-core-modules/wallet/const4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/strongoapp/with"
	"github.com/strongo/validation"
)

// PaymentModeTest / PaymentModeLive are the recognised values of
// TopupUserWalletRequest.PaymentMode. An empty PaymentMode is also valid for
// legacy callers whose origin mode was not captured.
const (
	PaymentModeTest = "test"
	PaymentModeLive = "live"
)

type TopupUserWalletRequest struct {
	// Product names the product wallet to credit; is mandatory (use
	// dbo4wallet.ProductSneat for the general wallet). Core builds the wallet key; the product must be
	// registered and allow top-ups (dbo4wallet.TopUpWalletKey).
	Product                 string `json:"product,omitempty"`
	Currency                string `json:"currency"`
	Amount                  int    `json:"amount"`
	InvoicePayload          string `json:"invoicePayload,omitempty"`
	MessengerChargeID       string `json:"messengerChargeID,omitempty"`
	PaymentProviderChargeID string `json:"paymentProviderChargeID,omitempty"`
	BotPlatform             string `json:"botPlatform,omitempty"`
	BotCode                 string `json:"botCode,omitempty"`
	MessengerUserID         string `json:"messengerUserID,omitempty"`
	// PaymentMode is the provenance of the payment-provider charge that funded
	// this credit: "test" | "live" | "" (empty for legacy callers). It is
	// persisted verbatim onto the resulting WalletTransactionDbo so every
	// credit's origin mode is auditable forever, independent of whatever
	// env/config produced it.
	PaymentMode string `json:"paymentMode,omitempty"`
}

func (v TopupUserWalletRequest) Validate() error {
	if v.Currency == "" {
		return validation.NewErrRequestIsMissingRequiredField("currency")
	}
	if dbo4wallet.IsGameCurrency(v.Currency) {
		// A game currency (e.g. coins) is free and non-purchasable: it must never
		// be credited via a payment provider (this is the only path that raises
		// CashIn, which would in turn make it withdrawable).
		return validation.NewErrBadRequestFieldValue("currency", dbo4wallet.ErrGameCurrencyNotAllowed.Error())
	}
	if _, err := dbo4wallet.TopUpWalletKey(v.Product, v.Currency); err != nil {
		return errBadProduct(err)
	}
	if v.Amount == 0 {
		return validation.NewErrRequestIsMissingRequiredField("amount")
	}
	if v.MessengerChargeID == "" && v.PaymentProviderChargeID == "" {
		return validation.NewErrRequestIsMissingRequiredField("messengerChargeID|paymentProviderChargeID")
	}
	switch v.PaymentMode {
	case "", PaymentModeTest, PaymentModeLive:
	default:
		return validation.NewErrBadRequestFieldValue("paymentMode", "expected 'test', 'live' or empty, got: "+v.PaymentMode)
	}
	return nil
}

var ErrAlreadyProcessed = errors.New("transaction is already processed")

// TopupChargeKeysCollection is the durable per-user dedup index for wallet
// top-ups — mirroring IdempotencyKeysCollection's Insert-in-the-same-transaction
// pattern (see wallet_move.go). The top-up's charge id (PaymentProviderChargeID,
// falling back to MessengerChargeID) is the record ID, and the record is
// INSERTED (not Set) in the SAME transaction as the balance credit.
//
// This is the authoritative dedupe path. Comparing the incoming charge id
// against only WalletItem.LastTransaction (the old approach) is NOT
// authoritative: LastTransaction is overwritten by whatever credit lands most
// recently, so a Stripe webhook redelivery of an EARLIER charge that arrives
// after any other wallet activity (a second top-up, an internal credit, ...)
// would no longer match LastTransaction and would be credited a second time.
// The ledger below is immune to that: it is keyed by the charge id itself and
// checked/written atomically inside the same transaction as the credit, so a
// replay is caught regardless of what happened to the wallet in between.
const TopupChargeKeysCollection = "walletTopupChargeKeys"

// topupChargeDbo is the dedup marker stored under TopupChargeKeysCollection.
type topupChargeDbo struct {
	with.CreatedAtField
	Currency string `json:"currency" firestore:"currency"`
	// Product names the product wallet the top-up credited (an old marker
	// has none, and a replay against it is a conflict). A refund to the card must debit this wallet.
	Product       string `json:"product,omitempty" firestore:"product,omitempty"`
	Amount        int    `json:"amount" firestore:"amount"`
	TransactionID string `json:"transactionID,omitempty" firestore:"transactionID,omitempty"`
	// PaymentMode mirrors TopupUserWalletRequest.PaymentMode for audit purposes.
	PaymentMode string `json:"paymentMode,omitempty" firestore:"paymentMode,omitempty"`
}

func (v *topupChargeDbo) Validate() error {
	if v.Currency == "" {
		return validation.NewErrRecordIsMissingRequiredField("currency")
	}
	if v.Product != "" {
		if err := dbo4wallet.ValidateProductSlug(v.Product); err != nil {
			return validation.NewErrBadRecordFieldValue("product", err.Error())
		}
	}
	if v.Amount == 0 {
		return validation.NewErrRecordIsMissingRequiredField("amount")
	}
	return v.CreatedAtField.Validate()
}

// refuseTopupReplay returns nil when the charge is new, ErrAlreadyProcessed when
// the stored marker has the same product, currency and amount, and
// ErrIdempotencyConflict otherwise. A marker without a product (an old marker) is always a conflict.
func refuseTopupReplay(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, key *record.Key, chargeID, product, currency string, amount int) error {
	marker := new(topupChargeDbo)
	err := tx.Get(ctx, record.NewRecordWithData(key, marker))
	if record.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to check wallet topup charge key: %w", err)
	}
	if marker.Product != product || marker.Currency != currency || marker.Amount != amount {
		return fmt.Errorf("%w: chargeID=%s", ErrIdempotencyConflict, chargeID)
	}
	return fmt.Errorf("%w: chargeID=%s", ErrAlreadyProcessed, chargeID)
}

func newTopupChargeKey(userID, chargeID string) *record.Key {
	userWalletKey := dal4userus.NewUserExtKey(userID, const4wallet.ExtensionID)
	return record.NewKeyWithParentAndID(userWalletKey, TopupChargeKeysCollection, chargeID)
}

func TopupUserWallet(ctx facade.ContextWithUser, request TopupUserWalletRequest) (transactionID string, balance int, err error) {
	if err = request.Validate(); err != nil {
		return
	}
	err = dal4userus.RunUserWorker(ctx, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, userWorkerParams *dal4userus.UserWorkerParams) (err error) {
		if transactionID, balance, err = topupUserWalletTxWorker(ctx, tx, userWorkerParams, request); err != nil {
			return
		}
		return err
	})
	return
}

func topupUserWalletTxWorker(
	ctx facade.ContextWithUser,
	tx dal.ReadwriteTransaction,
	userWorkerParams *dal4userus.UserWorkerParams,
	request TopupUserWalletRequest,
) (transactionID string, balance int, err error) {
	walletKey, err := dbo4wallet.TopUpWalletKey(request.Product, request.Currency)
	if err != nil {
		err = errBadProduct(err)
		return
	}
	if userWorkerParams.User.Data.Wallet == nil {
		userWorkerParams.User.Data.Wallet = make(map[string]dbo4wallet.WalletItem, 1)
	}
	walletItem := userWorkerParams.User.Data.Wallet[walletKey]
	userID := userWorkerParams.User.ID

	chargeID := request.PaymentProviderChargeID
	if chargeID == "" {
		chargeID = request.MessengerChargeID
	}

	// Authoritative in-transaction dedupe (see TopupChargeKeysCollection doc):
	// the charge id ledger record is checked here and INSERTED further below in
	// the SAME transaction as the balance credit. Unlike comparing against
	// WalletItem.LastTransaction, this catches a redelivery no matter what else
	// happened to the wallet in between.
	var topupChargeKey *record.Key
	if chargeID != "" {
		topupChargeKey = newTopupChargeKey(userID, chargeID)
		if err = refuseTopupReplay(ctx, tx, topupChargeKey, chargeID, request.Product, request.Currency, request.Amount); err != nil {
			return
		}
	}

	if request.BotPlatform != "" {
		if request.BotCode == "" {
			err = validation.NewErrRequestIsMissingRequiredField("botCode")
			return
		}
		// botcharges is a SECOND, complementary guard: it is keyed globally by
		// platform+bot+chargeID (no user in the key path), so it also catches the
		// same provider/messenger charge id being replayed against a DIFFERENT
		// user — a case the per-user ledger above cannot see.
		var isProcessedCharge bool
		if isProcessedCharge, err = botcharges.IsProcessedCharge(ctx, tx, request.BotPlatform, request.BotCode, chargeID); err != nil && !record.IsNotFound(err) {
			err = fmt.Errorf("failed to check if charge is processed: %w", err)
			return
		}
		if isProcessedCharge {
			// The global charge is bound to no product and, since this user has no
			// per-user marker, to no verifiable owner here: never acknowledge it as
			// "already processed" (the money may sit in another user or wallet).
			// Duplicate prevention stays: nothing is credited.
			err = fmt.Errorf("%w: chargeID=%s is recorded globally without a matching per-user marker", ErrIdempotencyConflict, chargeID)
			return
		}
	}

	if request.Amount > 0 {
		if walletItem.Balance > math.MaxInt-request.Amount {
			err = errors.New("balance overflow on topup")
			return
		}
		if walletItem.CashIn > math.MaxInt-request.Amount {
			err = errors.New("cashIn overflow on topup")
			return
		}
	}
	walletItem.Balance = walletItem.Balance + request.Amount
	// CashIn accumulates gross paid-in cash (the withdrawal ceiling). Only real
	// top-ups touch it; internal credits (CreditUserWallet) deliberately do not.
	walletItem.CashIn = walletItem.CashIn + request.Amount
	walletItem.LastTransaction.MessengerChargeID = request.MessengerChargeID
	walletItem.LastTransaction.ProviderPaymentChargeID = request.PaymentProviderChargeID
	userWorkerParams.User.Data.Wallet[walletKey] = walletItem
	userWorkerParams.UserUpdates = append(userWorkerParams.UserUpdates,
		update.ByFieldPath([]string{"wallet", walletKey}, walletItem))

	walletTransactionDbo := dbo4wallet.WalletTransactionDbo{
		Type:                    dbo4wallet.TransactionTypeCredit,
		Operation:               dbo4wallet.TopupOperation,
		Currency:                request.Currency,
		Product:                 request.Product,
		Amount:                  request.Amount,
		Balance:                 walletItem.Balance,
		AppPlatform:             request.BotPlatform,
		AppID:                   request.BotCode,
		InvoicePayload:          request.InvoicePayload,
		MessengerUserID:         request.MessengerUserID,
		MessengerChargeID:       request.MessengerChargeID,
		ProviderPaymentChargeID: request.PaymentProviderChargeID,
		PaymentMode:             request.PaymentMode,
	}
	now := time.Now()
	transactionID = dal4wallet.NewTransactionID(now)
	walletTransactionDbo.CreatedAt = now
	transactionEntry := dal4wallet.NewTransactionEntry(userID, transactionID, &walletTransactionDbo)

	if err = tx.Insert(ctx, transactionEntry.Record); err != nil {
		return
	}
	if topupChargeKey != nil {
		chargeDbo := &topupChargeDbo{
			Currency:      request.Currency,
			Product:       request.Product,
			Amount:        request.Amount,
			TransactionID: transactionID,
			PaymentMode:   request.PaymentMode,
		}
		chargeDbo.CreatedAt = now
		if err = tx.Insert(ctx, record.NewRecordWithData(topupChargeKey, chargeDbo)); err != nil {
			err = fmt.Errorf("failed to record wallet topup charge key: %w", err)
			return
		}
	}

	if request.BotCode != "" {
		if err = botcharges.SaveCharge(ctx, tx, request.BotPlatform, request.BotCode, &botcharges.ChargeDbo{
			Currency:            request.Currency,
			TotalAmount:         request.Amount,
			InvoicePayload:      request.InvoicePayload,
			MessengerUserID:     request.MessengerUserID,
			MessengerChargeID:   request.MessengerChargeID,
			ProviderChargeID:    request.PaymentProviderChargeID,
			UserID:              userWorkerParams.User.ID,
			WalletTransactionID: transactionID,
		}); err != nil {
			return
		}
	}
	balance = walletItem.Balance
	userWorkerParams.User.Record.MarkAsChanged()
	return
}
