// Copyright 2026 Sneat
package facade4wallet

import (
	"errors"
	"reflect"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
)

// GetUserTransactionInSession reads the selected transaction under the supplied
// principal using the caller's owning session. It opens no database/transaction.
// Receipt absence and all original provenance fields are returned unchanged;
// financial eligibility and provider provenance remain the consumer's concern.
func GetUserTransactionInSession(ctx facade.ContextWithUser, reads dal.ReadSession, transactionID string) (dal4wallet.TransactionEntry, error) {
	if nilWalletTransactionReaderValue(ctx) || nilWalletTransactionReaderValue(reads) || transactionID == "" {
		return dal4wallet.TransactionEntry{}, errors.New("user context, read session and transactionID required")
	}
	user := ctx.User()
	if nilWalletTransactionReaderValue(user) {
		return dal4wallet.TransactionEntry{}, errors.New("transaction principal required")
	}
	userID := user.GetUserID()
	if userID == "" {
		return dal4wallet.TransactionEntry{}, errors.New("transaction principal required")
	}
	entry := dal4wallet.NewTransactionEntry(userID, transactionID, new(dbo4wallet.WalletTransactionDbo))
	if err := reads.Get(ctx, entry.Record); err != nil {
		return dal4wallet.TransactionEntry{}, err
	}
	// Do not let either the session's retained record or the returned entry own
	// the other's mutable historical result/refund timestamp.
	data := *entry.Data
	if data.Result != nil {
		result := *data.Result
		data.Result = &result
	}
	if data.RefundedAt != nil {
		at := *data.RefundedAt
		data.RefundedAt = &at
	}
	return dal4wallet.NewTransactionEntry(userID, transactionID, &data), nil
}

func nilWalletTransactionReaderValue(v any) bool {
	if v == nil {
		return true
	}
	switch r := reflect.ValueOf(v); r.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return r.IsNil()
	default:
		return false
	}
}
