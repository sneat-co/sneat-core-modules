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
	if dbo4wallet.IsScopedCurrency(v.Currency) {
		spec, err := dbo4wallet.ValidateScopeMove(v.Currency, dbo4wallet.TopupOperation)
		if err != nil || !spec.TopUpAllowed {
			return fmt.Errorf("%w: %s", dbo4wallet.ErrScopedCurrencyNotAllowed, v.Currency)
		}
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
	Currency      string `json:"currency" firestore:"currency"`
	Amount        int    `json:"amount" firestore:"amount"`
	TransactionID string `json:"transactionID,omitempty" firestore:"transactionID,omitempty"`
	// PaymentMode mirrors TopupUserWalletRequest.PaymentMode for audit purposes.
	PaymentMode string `json:"paymentMode,omitempty" firestore:"paymentMode,omitempty"`
}

func (v *topupChargeDbo) Validate() error {
	if v.Currency == "" {
		return validation.NewErrRecordIsMissingRequiredField("currency")
	}
	if v.Amount == 0 {
		return validation.NewErrRecordIsMissingRequiredField("amount")
	}
	return v.CreatedAtField.Validate()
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
	staged, err := stageTopupUserWallet(ctx, tx, userWorkerParams, request)
	if err != nil {
		return "", 0, err
	}
	if err = staged.apply(ctx, tx, userWorkerParams); err != nil {
		return staged.entry.ID, 0, err
	}
	return staged.entry.ID, staged.item.Balance, nil
}

func stageTopupUserWallet(
	ctx facade.ContextWithUser,
	tx dal.ReadwriteTransaction,
	userWorkerParams *dal4userus.UserWorkerParams,
	request TopupUserWalletRequest,
) (staged *walletTopupStage, err error) {
	walletItem := userWorkerParams.User.Data.Wallet[request.Currency]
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
		var alreadyProcessed bool
		if alreadyProcessed, err = tx.Exists(ctx, topupChargeKey); err != nil {
			err = fmt.Errorf("failed to check wallet topup charge key: %w", err)
			return
		}
		if alreadyProcessed {
			err = fmt.Errorf("%w: chargeID=%s", ErrAlreadyProcessed, chargeID)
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
			err = ErrAlreadyProcessed
			return
		}
	}

	var nextSeq int
	if nextSeq, err = checkNextSeq(walletItem.Seq); err != nil {
		return
	}

	if walletItem.Balance > math.MaxInt-request.Amount {
		err = errors.New("balance overflow on topup")
		return
	}
	if walletItem.CashIn > math.MaxInt-request.Amount {
		err = errors.New("cashIn overflow on topup")
		return
	}

	bBefore := walletItem.Balance
	walletItem.Balance = walletItem.Balance + request.Amount
	// CashIn accumulates gross paid-in cash (the withdrawal ceiling). Only real
	// top-ups touch it; internal credits (CreditUserWallet) deliberately do not.
	walletItem.CashIn = walletItem.CashIn + request.Amount
	recovered := 0
	if bBefore < 0 {
		rec := -bBefore
		if request.Amount < rec {
			rec = request.Amount
		}
		recovered = rec
	}

	maxOverdraft := 0
	isScoped := dbo4wallet.IsScopedCurrency(request.Currency)
	var spec dbo4wallet.ScopeSpec
	if isScoped {
		spec, _ = dbo4wallet.GetScopeSpec(dbo4wallet.ScopeProduct(request.Currency))
		maxOverdraft = spec.MaxOverdraft
	}
	applyWalletItemBounds(&walletItem, request.Currency, maxOverdraft, nextSeq)

	walletItem.LastTransaction.MessengerChargeID = request.MessengerChargeID
	walletItem.LastTransaction.ProviderPaymentChargeID = request.PaymentProviderChargeID

	walletTransactionDbo := dbo4wallet.WalletTransactionDbo{
		Type:                    dbo4wallet.TransactionTypeCredit,
		Operation:               dbo4wallet.TopupOperation,
		Currency:                request.Currency,
		Amount:                  request.Amount,
		Balance:                 walletItem.Balance,
		AppPlatform:             request.BotPlatform,
		AppID:                   request.BotCode,
		InvoicePayload:          request.InvoicePayload,
		MessengerUserID:         request.MessengerUserID,
		MessengerChargeID:       request.MessengerChargeID,
		ProviderPaymentChargeID: request.PaymentProviderChargeID,
		PaymentMode:             request.PaymentMode,
		Seq:                     walletItem.Seq,
		Recovered:               recovered,
	}
	if isScoped {
		walletTransactionDbo.Scope = spec.Product
	}
	now := time.Now()
	transactionID := dal4wallet.NewTransactionID(now)
	walletTransactionDbo.Result = dbo4wallet.NewWalletMoveResult(walletItem, walletTransactionDbo.Overdrawn, walletTransactionDbo.Recovered)
	walletTransactionDbo.CreatedAt = now
	transactionEntry := dal4wallet.NewTransactionEntry(userID, transactionID, &walletTransactionDbo)

	return &walletTopupStage{entry: transactionEntry, item: walletItem, request: request, chargeKey: topupChargeKey}, nil
}

type walletTopupStage struct {
	entry     dal4wallet.TransactionEntry
	item      dbo4wallet.WalletItem
	request   TopupUserWalletRequest
	chargeKey *record.Key
}

func (s *walletTopupStage) apply(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) (err error) {
	request := s.request
	if err = tx.Insert(ctx, s.entry.Record); err != nil {
		return err
	}
	if s.chargeKey != nil {
		marker := &topupChargeDbo{Currency: request.Currency, Amount: request.Amount, TransactionID: s.entry.ID, PaymentMode: request.PaymentMode}
		marker.CreatedAt = s.entry.Data.CreatedAt
		if err = tx.Insert(ctx, record.NewRecordWithData(s.chargeKey, marker)); err != nil {
			return fmt.Errorf("failed to record wallet topup charge key: %w", err)
		}
	}
	if request.BotCode != "" {
		if err = botcharges.SaveCharge(ctx, tx, request.BotPlatform, request.BotCode, &botcharges.ChargeDbo{Currency: request.Currency, TotalAmount: request.Amount, InvoicePayload: request.InvoicePayload, MessengerUserID: request.MessengerUserID, MessengerChargeID: request.MessengerChargeID, ProviderChargeID: request.PaymentProviderChargeID, UserID: params.User.ID, WalletTransactionID: s.entry.ID}); err != nil {
			return err
		}
	}
	if params.User.Data.Wallet == nil {
		params.User.Data.Wallet = make(map[string]dbo4wallet.WalletItem, 1)
	}
	params.User.Data.Wallet[request.Currency] = s.item
	params.UserUpdates = append(params.UserUpdates, update.ByFieldPath([]string{"wallet", request.Currency}, s.item))
	params.User.Record.MarkAsChanged()
	return nil
}
