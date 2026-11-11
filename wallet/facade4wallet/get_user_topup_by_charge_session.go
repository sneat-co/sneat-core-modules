// Copyright 2026 Sneat
package facade4wallet

import (
	"errors"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
)

// GetUserTopupByChargeInSession recovers an already committed top-up through its
// authoritative charge marker in the caller's owning session. It does not credit
// money, resolve a database or infer provider account/mode/capacity provenance.
func GetUserTopupByChargeInSession(ctx facade.ContextWithUser, reads dal.ReadSession, chargeID string) (dal4wallet.TransactionEntry, error) {
	if nilWalletTransactionReaderValue(ctx) || nilWalletTransactionReaderValue(reads) || chargeID == "" {
		return dal4wallet.TransactionEntry{}, errors.New("user context, read session and chargeID required")
	}
	user := ctx.User()
	if nilWalletTransactionReaderValue(user) {
		return dal4wallet.TransactionEntry{}, errors.New("topup principal required")
	}
	userID := user.GetUserID()
	if userID == "" {
		return dal4wallet.TransactionEntry{}, errors.New("topup principal required")
	}
	marker := new(topupChargeDbo)
	if err := reads.Get(ctx, record.NewRecordWithData(newTopupChargeKey(userID, chargeID), marker)); err != nil {
		return dal4wallet.TransactionEntry{}, err
	}
	if marker.Validate() != nil || marker.Amount <= 0 || marker.TransactionID == "" {
		return dal4wallet.TransactionEntry{}, errors.New("complete topup charge marker required")
	}
	switch marker.PaymentMode {
	case "", PaymentModeTest, PaymentModeLive:
	default:
		return dal4wallet.TransactionEntry{}, errors.New("invalid topup charge mode")
	}
	current := ctx.User()
	if nilWalletTransactionReaderValue(current) || current.GetUserID() != userID {
		return dal4wallet.TransactionEntry{}, errors.New("topup principal changed during read")
	}
	entry, err := GetUserTransactionInSession(ctx, reads, marker.TransactionID)
	if err != nil {
		return dal4wallet.TransactionEntry{}, err
	}
	d := entry.Data
	selected := d.ProviderPaymentChargeID
	if selected == "" {
		selected = d.MessengerChargeID
	}
	expected := dal4wallet.NewTransactionEntry(userID, marker.TransactionID, new(dbo4wallet.WalletTransactionDbo))
	if entry.ID != marker.TransactionID || entry.Key.String() != expected.Key.String() || d.Validate() != nil || d.Type != dbo4wallet.TransactionTypeCredit || d.Operation != dbo4wallet.TopupOperation || d.Currency != marker.Currency || d.Scope != dbo4wallet.ScopeProduct(d.Currency) || d.Amount != marker.Amount || d.PaymentMode != marker.PaymentMode || selected != chargeID || !d.CreatedAt.Equal(marker.CreatedAt) {
		return dal4wallet.TransactionEntry{}, errors.New("topup charge marker and transaction disagree")
	}
	return entry, nil
}
