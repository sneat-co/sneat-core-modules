package facade4wallet

import (
	"context"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/validation"
)

type DirectPaymentRequest struct {
	// Product must be empty: a direct payment records real money moving through
	// the app and never touches a product wallet.
	Product                 string `json:"product,omitempty"`
	Operation               string `json:"operation"`
	Currency                string `json:"currency"`
	Amount                  int    `json:"amount"`
	InvoicePayload          string `json:"invoicePayload"`
	AppPlatform             string `json:"appPlatform"`
	AppID                   string `json:"appID"`
	MessengerChargeID       string `json:"messengerChargeID,omitempty"`
	PaymentProviderChargeID string `json:"paymentProviderChargeID,omitempty"`
}

func (v DirectPaymentRequest) Validate() error {
	if v.Currency == "" {
		return validation.NewErrRequestIsMissingRequiredField("currency")
	}
	if dbo4wallet.IsGameCurrency(v.Currency) {
		// Direct payments record real money moving through the app; a free game
		// currency is never a real payment.
		return validation.NewErrBadRequestFieldValue("currency", dbo4wallet.ErrGameCurrencyNotAllowed.Error())
	}
	if v.Product != "" {
		return validation.NewErrBadRequestFieldValue("product", dbo4wallet.ErrScopedCurrencyNotAllowed.Error())
	}
	if v.Amount == 0 {
		return validation.NewErrRequestIsMissingRequiredField("amount")
	}
	if v.Amount < 0 {
		return validation.NewErrBadRequestFieldValue("amount", "must be positive")
	}
	if v.AppPlatform == "" {
		return validation.NewErrRequestIsMissingRequiredField("appPlatform")
	}
	if v.AppID == "" {
		return validation.NewErrRequestIsMissingRequiredField("appID")
	}
	return nil
}

type DirectPaymentResponse struct {
}

func RecordDirectPayment(
	ctx facade.ContextWithUser,
	request DirectPaymentRequest,
) (
	resp DirectPaymentResponse, err error,
) {
	if err = request.Validate(); err != nil {
		return
	}
	err = dal4userus.RunUserWorker(ctx, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, userWorkerParams *dal4userus.UserWorkerParams) (err error) {
		if resp, err = recordDirectPaymentTx(ctx, tx, userWorkerParams, request); err != nil {
			return
		}
		return err
	})
	return
}

func recordDirectPaymentTx(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	userWorkerParams *dal4userus.UserWorkerParams,
	request DirectPaymentRequest,
) (
	resp DirectPaymentResponse, err error,
) {
	walletKey, err := dbo4wallet.WalletKey("", request.Currency)
	if err != nil {
		err = validation.NewErrBadRequestFieldValue("currency", err.Error())
		return
	}
	walletItem := userWorkerParams.User.Data.Wallet[walletKey]
	userID := userWorkerParams.User.ID
	now := time.Now()

	// Distinct string ids (random suffix) — no sleep needed to avoid collision.
	topupID := dal4wallet.NewTransactionID(now)
	withdrawID := dal4wallet.NewTransactionID(now)

	topupTransactionDbo, topupTransactionEntry := newDirectPaymentEntry(dbo4wallet.TransactionTypeCredit, userID, topupID, now, request, request.Amount, walletItem.Balance+request.Amount)
	withdrawTransactionDbo, withdrawTransactionEntry := newDirectPaymentEntry(dbo4wallet.TransactionTypeDebit, userID, withdrawID, now, request, -request.Amount, walletItem.Balance)

	topupTransactionDbo.RelatedTransactionID = withdrawID
	withdrawTransactionDbo.RelatedTransactionID = topupID

	transactions := []record.Record{
		topupTransactionEntry.Record,
		withdrawTransactionEntry.Record,
	}
	if err = tx.InsertMulti(ctx, transactions); err != nil {
		return
	}
	return
}

func newDirectPaymentEntry(
	transactionType dbo4wallet.TransactionType,
	userID, id string,
	now time.Time,
	request DirectPaymentRequest,
	amount, balance int,
) (dbo *dbo4wallet.WalletTransactionDbo, entry dal4wallet.TransactionEntry) {
	dbo = &dbo4wallet.WalletTransactionDbo{
		Type:                    transactionType,
		Operation:               request.Operation,
		Currency:                request.Currency,
		Amount:                  amount,
		Balance:                 balance,
		AppPlatform:             request.AppPlatform,
		AppID:                   request.AppID,
		MessengerChargeID:       request.MessengerChargeID,
		ProviderPaymentChargeID: request.PaymentProviderChargeID,
	}
	dbo.CreatedAt = now
	entry = dal4wallet.NewTransactionEntry(userID, id, dbo)
	return
}
